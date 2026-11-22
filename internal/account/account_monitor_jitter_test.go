package account

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCooldownMonitor_BoundedConcurrency(t *testing.T) {
	m := NewManager()
	past := time.Now().Add(-10 * time.Minute).UnixMilli()

	const total = 5
	m.Lock()
	for i := 0; i < total; i++ {
		m.accounts = append(m.accounts, &Account{
			ID:            fmt.Sprintf("bounded-acc-%d", i),
			Email:         fmt.Sprintf("bounded%d@example.com", i),
			Provider:      "antigravity",
			Enabled:       true,
			CooldownUntil: past,
			Cooldowns:     map[string]int64{"gemini": past},
			AccessToken:   "tok",
		})
	}
	m.Unlock()

	var active atomic.Int32
	var maxObserved atomic.Int32
	var doneCount atomic.Int32
	var wg sync.WaitGroup
	wg.Add(total)

	m.FetchQuota = func(a *Account) (*QuotaResult, error) {
		defer wg.Done()
		cur := active.Add(1)
		for {
			prev := maxObserved.Load()
			if cur <= prev || maxObserved.CompareAndSwap(prev, cur) {
				break
			}
		}
		time.Sleep(60 * time.Millisecond)
		active.Add(-1)
		doneCount.Add(1)
		return &QuotaResult{Tier: "Pro"}, nil
	}

	m.CheckCooldownAccounts()

	waitCh := make(chan struct{})
	go func() {
		wg.Wait()
		close(waitCh)
	}()

	select {
	case <-waitCh:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for bounded cooldown checks; completed=%d/%d", doneCount.Load(), total)
	}

	if maxObserved.Load() > cooldownCheckMaxConcurrent {
		t.Errorf("max concurrent FetchQuota = %d, want <= %d", maxObserved.Load(), cooldownCheckMaxConcurrent)
	}
	if doneCount.Load() != total {
		t.Errorf("completed = %d, want %d", doneCount.Load(), total)
	}
}

package settings

import "testing"

func TestIdleCompactConfig_Normalize(t *testing.T) {
	// 零值输入应回退安全默认值且默认关闭
	def := NormalizeIdleCompactConfig(IdleCompactConfig{})
	if def.Enabled {
		t.Fatalf("expected default Enabled=false")
	}
	if def.IdleThresholdSecs != DefaultIdleCompactThresholdSecs {
		t.Fatalf("expected IdleThresholdSecs=%d, got %d", DefaultIdleCompactThresholdSecs, def.IdleThresholdSecs)
	}
	if def.MinContextTokens != DefaultIdleCompactMinContextTokens {
		t.Fatalf("expected MinContextTokens=%d, got %d", DefaultIdleCompactMinContextTokens, def.MinContextTokens)
	}
	if def.SummaryModel != IdleCompactSummaryModelFollowMain {
		t.Fatalf("expected default SummaryModel=%q, got %q", IdleCompactSummaryModelFollowMain, def.SummaryModel)
	}
	if def.KeepRecentTurns != DefaultIdleCompactKeepRecentTurns {
		t.Fatalf("expected KeepRecentTurns=%d, got %d", DefaultIdleCompactKeepRecentTurns, def.KeepRecentTurns)
	}

	// 验证传入具体号池模型名时保持兼容保留，不被默认值覆盖
	customModelCfg := NormalizeIdleCompactConfig(IdleCompactConfig{
		Enabled:      true,
		SummaryModel: " gemini-3.5-flash-low ",
	})
	if customModelCfg.SummaryModel != "gemini-3.5-flash-low" {
		t.Fatalf("expected explicit SummaryModel trimmed and preserved, got %q", customModelCfg.SummaryModel)
	}

	// 越界钳位测试
	clampedLow := NormalizeIdleCompactConfig(IdleCompactConfig{
		Enabled:           true,
		IdleThresholdSecs: 5,
		MinContextTokens:  100,
		SummaryModel:      "  " + IdleCompactSummaryModelFollowMain + "  ",
		KeepRecentTurns:   -1,
	})
	if !clampedLow.Enabled {
		t.Fatalf("expected Enabled=true")
	}
	if clampedLow.IdleThresholdSecs != MinIdleCompactThresholdSecs {
		t.Errorf("expected clamped low IdleThresholdSecs=%d, got %d", MinIdleCompactThresholdSecs, clampedLow.IdleThresholdSecs)
	}
	if clampedLow.MinContextTokens != MinIdleCompactMinContextTokens {
		t.Errorf("expected clamped low MinContextTokens=%d, got %d", MinIdleCompactMinContextTokens, clampedLow.MinContextTokens)
	}
	if clampedLow.SummaryModel != IdleCompactSummaryModelFollowMain {
		t.Errorf("expected preserved SummaryModel=%q, got %q", IdleCompactSummaryModelFollowMain, clampedLow.SummaryModel)
	}
	if clampedLow.KeepRecentTurns != DefaultIdleCompactKeepRecentTurns {
		t.Errorf("expected <=0 KeepRecentTurns fallback %d, got %d", DefaultIdleCompactKeepRecentTurns, clampedLow.KeepRecentTurns)
	}

	clampedHigh := NormalizeIdleCompactConfig(IdleCompactConfig{
		Enabled:           true,
		IdleThresholdSecs: 999999,
		MinContextTokens:  99999999,
		SummaryModel:      "gemini-3-flash",
		KeepRecentTurns:   99,
	})
	if clampedHigh.IdleThresholdSecs != MaxIdleCompactThresholdSecs {
		t.Errorf("expected clamped high IdleThresholdSecs=%d, got %d", MaxIdleCompactThresholdSecs, clampedHigh.IdleThresholdSecs)
	}
	if clampedHigh.MinContextTokens != MaxIdleCompactMinContextTokens {
		t.Errorf("expected clamped high MinContextTokens=%d, got %d", MaxIdleCompactMinContextTokens, clampedHigh.MinContextTokens)
	}
	if clampedHigh.KeepRecentTurns != MaxIdleCompactKeepRecentTurns {
		t.Errorf("expected clamped high KeepRecentTurns=%d, got %d", MaxIdleCompactKeepRecentTurns, clampedHigh.KeepRecentTurns)
	}
}

func TestIdleCompactConfig_Persistence(t *testing.T) {
	tempDir := t.TempDir()
	mgr := NewManager()
	mgr.Init(tempDir)

	initial := mgr.GetIdleCompactConfig()
	if initial.Enabled {
		t.Fatalf("expected initial IdleCompact.Enabled to be false")
	}
	if initial.IdleThresholdSecs != DefaultIdleCompactThresholdSecs {
		t.Fatalf("expected initial IdleThresholdSecs=%d, got %d", DefaultIdleCompactThresholdSecs, initial.IdleThresholdSecs)
	}

	want := IdleCompactConfig{
		Enabled:           true,
		IdleThresholdSecs: 600,
		MinContextTokens:  60000,
		SummaryModel:      "gemini-3-flash",
		KeepRecentTurns:   3,
	}
	if err := mgr.SetIdleCompactConfig(want); err != nil {
		t.Fatalf("SetIdleCompactConfig failed: %v", err)
	}

	mgr2 := NewManager()
	mgr2.Init(tempDir)
	got := mgr2.GetIdleCompactConfig()
	if got != want {
		t.Fatalf("reloaded IdleCompact mismatch: got %+v, want %+v", got, want)
	}
}

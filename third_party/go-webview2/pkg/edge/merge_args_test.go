//go:build windows

package edge

import "testing"

func TestMergeAdditionalBrowserArgs(t *testing.T) {
	base := `--disable-gpu --disable-features=msSmartScreenProtection`
	extra := `--mute-audio --disable-features=Translate,msSmartScreenProtection,MediaRouter --renderer-process-limit=1 --js-flags="--max-old-space-size=128 --expose-gc"`

	got := mergeAdditionalBrowserArgs(base, extra)
	want := `--disable-gpu --mute-audio --renderer-process-limit=1 --js-flags="--max-old-space-size=128 --expose-gc" --disable-features=msSmartScreenProtection,Translate,MediaRouter`
	if got != want {
		t.Fatalf("mergeAdditionalBrowserArgs mismatch:\ngot:  %s\nwant: %s", got, want)
	}
}

package usageview

import "testing"

func TestViewNumberForms(t *testing.T) {
	for n, want := range map[int64]string{1_234_567_890: "1.23B", 240_512_345: "240.5M", 18_826_843: "18.83M", 311_016: "311K", 6184: "6.2K", 999: "999", 0: "0"} {
		if got := compact(n); got != want {
			t.Fatalf("compact(%d) = %s, want %s", n, got, want)
		}
	}
	if exact(18_826_843) != "18,826,843" || money("1234567.5") != "$1,234,567.5" || money("0.07") != "$0.07" || percent(0.0056) != "0.6%" || percent(0.967) != "97%" {
		t.Fatal("number forms")
	}
	if niceTop(18_826_843*1.02) != 2e7 || axisLabel(2e7) != "20M" || axisLabel(1.5e3) != "1.5K" {
		t.Fatal("axis forms")
	}
}

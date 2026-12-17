package llm

import "testing"

func TestReasoningEffortLevels(t *testing.T) {
	want := []string{"none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra"}
	got := ReasoningEfforts()
	if len(got) != len(want) {
		t.Fatalf("levels = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] || !ReasoningEffort(got[i]).Valid() {
			t.Fatalf("levels[%d] = %q, want valid %q", i, got[i], want[i])
		}
	}
	if DefaultReasoningEffort != ReasoningEffortMedium {
		t.Fatalf("default = %q, want medium", DefaultReasoningEffort)
	}
}

func TestParseReasoningEffort(t *testing.T) {
	cases := []struct {
		in   string
		want ReasoningEffort
		ok   bool
	}{
		{"none", ReasoningEffortNone, true},
		{"minimal", ReasoningEffortMinimal, true},
		{"low", ReasoningEffortLow, true},
		{" MEDIUM ", ReasoningEffortMedium, true},
		{"high", ReasoningEffortHigh, true},
		{"xhigh", ReasoningEffortXHigh, true},
		{"XHIGH", ReasoningEffortXHigh, true},
		{"max", ReasoningEffortMax, true},
		{"ultra", ReasoningEffortUltra, true},
		{"turbo", "turbo", false},
		{"", "", false},
	}
	for _, c := range cases {
		got, ok := ParseReasoningEffort(c.in)
		if ok != c.ok || got != c.want {
			t.Fatalf("ParseReasoningEffort(%q) = %q,%v; want %q,%v", c.in, got, ok, c.want, c.ok)
		}
	}
}

func TestNormalizeReasoningEfforts(t *testing.T) {
	got := NormalizeReasoningEfforts([]string{"minimal", "high", "ultra", "high", "turbo", "NONE"})
	want := []string{"minimal", "high", "ultra", "none"}
	if len(got) != len(want) {
		t.Fatalf("normalized = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("normalized = %v, want %v", got, want)
		}
	}
	if got := NormalizeReasoningEfforts(nil); got != nil {
		t.Fatalf("nil input = %v, want nil", got)
	}
}

func TestClampReasoningEffort(t *testing.T) {
	cases := []struct {
		name    string
		e       ReasoningEffort
		allowed []string
		want    ReasoningEffort
	}{
		{"unrestricted keeps choice", ReasoningEffortUltra, nil, ReasoningEffortUltra},
		{"exact match", ReasoningEffortHigh, []string{"low", "high", "max"}, ReasoningEffortHigh},
		{"nearest tie chooses shallower", ReasoningEffortMedium, []string{"low", "high"}, ReasoningEffortLow},
		{"nearest tie above/below keeps shallower", ReasoningEffortXHigh, []string{"low", "high", "max"}, ReasoningEffortHigh},
		{"nearest above", ReasoningEffortXHigh, []string{"low", "medium", "max"}, ReasoningEffortMax},
		{"nearest below", ReasoningEffortXHigh, []string{"low", "medium", "high"}, ReasoningEffortHigh},
		{"none clamps to lowest allowed", ReasoningEffortNone, []string{"high", "low", "max"}, ReasoningEffortLow},
		{"unknown preference picks shallowest", "turbo", []string{"high", "low", "max"}, ReasoningEffortLow},
		{"non-canonical allowed keeps value", ReasoningEffortHigh, []string{"turbo"}, ReasoningEffortHigh},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := ClampReasoningEffort(c.e, c.allowed); got != c.want {
				t.Fatalf("ClampReasoningEffort(%q, %v) = %q, want %q", c.e, c.allowed, got, c.want)
			}
		})
	}
}

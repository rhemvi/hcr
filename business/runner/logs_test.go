package runner

import "testing"

func TestLogTarget(t *testing.T) {
	rows := []Row{
		{Root: "/other", ID: "build", Address: "t1", Live: true},
		{Root: "/here", ID: "build", Address: "t3", output: &taskOutput{steps: []Step{{Address: "t2"}, {Address: "t3"}}}},
		{Root: "/there", ID: "build", Address: "lab/t3", Machine: "lab", MachineID: "id", Registered: true},
	}
	for id, want := range map[string]string{"build": "t3", "t1": "t1", "t2": "t3", "t3": "t3", "lab/t3": "lab/t3"} {
		row, err := logTarget(rows, "/here", id)
		if err != nil || row.Address != want {
			t.Errorf("logs %s: got %s, %v; want %s", id, row.Address, err, want)
		}
	}
	rows = append(rows, Row{Root: "/here", ID: "lab/t3"})
	if _, err := logTarget(rows, "/here", "lab/t3"); err == nil {
		t.Error("selected an ambiguous remote address")
	}
}

func TestLogDelta(t *testing.T) {
	for _, tc := range []struct{ old, current, want string }{
		{"", "first", "first"},
		{"first", "first", ""},
		{"first", "first\nfirst", "first"},
		{"a\nb\nc", "b\nc\nd\ne", "d\ne"},
		{"a\nb\nc", "d\ne", "d\ne"},
		{"1\n2", "20\n21", "20\n21"},
		{"a\nb", "b", ""},
		{"done\n1%", "done\n2%", "2%"},
		{"a", "a\n\nb", "\nb"},
	} {
		if got := logDelta(tc.old, tc.current); got != tc.want {
			t.Errorf("%q -> %q: got %q; want %q", tc.old, tc.current, got, tc.want)
		}
	}
}

func TestLogTail(t *testing.T) {
	for _, tc := range []struct {
		text, want string
		n, left    int
	}{
		{"", "", 3, 3},
		{"a\nb", "", 0, 0},
		{"a\nb", "b", 1, 0},
		{"a\nb", "a\nb", 2, 0},
		{"a\nb", "a\nb", 4, 2},
		{"a\n\nb", "\nb", 2, 0},
	} {
		got, remaining := lastLines(tc.text, tc.n)
		if got != tc.want || remaining != tc.left {
			t.Errorf("tail %d of %q: got %q, %d; want %q, %d", tc.n, tc.text, got, remaining, tc.want, tc.left)
		}
	}
}

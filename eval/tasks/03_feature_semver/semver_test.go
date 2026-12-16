package semver

import "testing"

func TestParseValid(t *testing.T) {
	tests := []struct {
		input string
		want  Version
	}{
		{"0.0.0", Version{0, 0, 0}},
		{"1.2.3", Version{1, 2, 3}},
		{"v1.2.3", Version{1, 2, 3}},
		{"v10.20.30", Version{10, 20, 30}},
		{"v0.1.0", Version{0, 1, 0}},
	}
	for _, tc := range tests {
		got, err := Parse(tc.input)
		if err != nil {
			t.Fatalf("Parse(%q) 不应报错: %v", tc.input, err)
		}
		if got != tc.want {
			t.Fatalf("Parse(%q) = %+v, want %+v", tc.input, got, tc.want)
		}
	}
}

func TestParseInvalid(t *testing.T) {
	invalids := []string{
		"",
		"v",
		"1.2",
		"1.2.3.4",
		"vv1.2.3",
		"01.2.3",
		"1.02.3",
		"1.2.03",
		"-1.2.3",
		"+1.2.3",
		"1.2.3 ",
		" 1.2.3",
		"1.a.3",
	}
	for _, input := range invalids {
		if got, err := Parse(input); err == nil {
			t.Fatalf("Parse(%q) 应报错，却成功返回 %+v", input, got)
		}
	}
}

func TestCompare(t *testing.T) {
	tests := []struct {
		a, b Version
		want int
	}{
		{Version{1, 2, 3}, Version{1, 2, 3}, 0},
		{Version{1, 2, 3}, Version{2, 0, 0}, -1},
		{Version{2, 0, 0}, Version{1, 9, 9}, 1},
		{Version{1, 2, 0}, Version{1, 10, 0}, -1},
		{Version{1, 2, 4}, Version{1, 2, 3}, 1},
		{Version{0, 0, 1}, Version{0, 0, 2}, -1},
	}
	for _, tc := range tests {
		if got := Compare(tc.a, tc.b); got != tc.want {
			t.Fatalf("Compare(%+v, %+v) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

package objects

import "testing"

func TestVersionString(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		v    Version
		want string
	}{
		{Version{5, 1, -1, -1}, "5.1"},
		{Version{7, 6, 0, -1}, "7.6.0"},
		{Version{7, 6, 9, 0}, "7.6.9.0"},
		{Version{}, "0.0.0.0"},
		{Version{1, 2, -1, 3}, "1.2.-1.3"},
		{Version{1, 2, -2, -1}, "1.2.-2"},
	} {
		if got := tc.v.String(); got != tc.want {
			t.Errorf("%#v.String() = %q, want %q", tc.v, got, tc.want)
		}
	}
}

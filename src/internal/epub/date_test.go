package epub

import "testing"

func TestNormalizePublicationDate(t *testing.T) {
	for _, tt := range []struct{ raw, want string }{
		{"", ""},
		{"0101-01-01T00:00:00+00:00", ""},
		{"0101-01-01T07:00:00+00:00", ""},
		{"0001-01-01", ""},
		{"0101", "0101"},
		{"0850-02-03", "0850-02-03"},
		{"2026", "2026"},
		{"2026-02", "2026-02"},
		{"2026-02-03T23:00:00-07:00", "2026-02-03"},
		{"2010-09-07 20:08:28.992531+01:00", "2010-09-07"},
		{"2/3/2026", "2026-02-03"},
		{"not a date", "not a date"},
	} {
		if got := NormalizePublicationDate(tt.raw); got != tt.want {
			t.Errorf("NormalizePublicationDate(%q) = %q, want %q", tt.raw, got, tt.want)
		}
	}
}

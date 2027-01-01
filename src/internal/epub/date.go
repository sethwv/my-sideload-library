package epub

import (
	"strings"
	"time"
)

// NormalizePublicationDate preserves year/month precision but discards time
// zones and times of day, which are not part of a publication date. Unknown
// formats are retained. Known exporter placeholder dates are treated as absent,
// without rejecting genuinely old publication years.
func NormalizePublicationDate(raw string) string {
	raw = strings.TrimSpace(raw)
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05Z07:00", "2006-01-02", "2006-01", "2006", "1/2/2006"} {
		t, err := time.Parse(layout, raw)
		if err != nil {
			continue
		}
		if layout != "2006" && layout != "2006-01" && t.Month() == 1 && t.Day() == 1 &&
			(t.Year() == 0 || t.Year() == 1 || t.Year() == 101) {
			return ""
		}
		switch layout {
		case "2006", "2006-01":
			return raw
		default:
			return t.Format("2006-01-02")
		}
	}
	return raw
}

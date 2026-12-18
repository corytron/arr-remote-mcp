package bazarr

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

// Bazarr sends flags as "True"/"False", scores as "92.5%", years as strings
// and times without a zone. These helpers read any of the forms it uses.

// flexBool reads true, "True", "false", 1, null and "" as a bool.
type flexBool bool

func (b *flexBool) UnmarshalJSON(raw []byte) error {
	s := strings.ToLower(strings.Trim(strings.TrimSpace(string(raw)), `"`))
	*b = s == "true" || s == "1" || s == "yes"
	return nil
}

// flexNum reads 12, "12", 12.0 as an int; null and "" are not OK.
type flexNum struct {
	V  int
	OK bool
}

func (n *flexNum) UnmarshalJSON(raw []byte) error {
	s := strings.Trim(strings.TrimSpace(string(raw)), `"`)
	if s == "" || s == "null" {
		*n = flexNum{}
		return nil
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		*n = flexNum{V: int(f), OK: true}
		return nil
	}
	*n = flexNum{}
	return nil
}

func (n flexNum) ptr() *int {
	if !n.OK {
		return nil
	}
	v := n.V
	return &v
}

// flexScore reads "92.5%", "92.5", 92 as a percent; null and "" are not OK.
type flexScore struct {
	V  float64
	OK bool
}

func (n *flexScore) UnmarshalJSON(raw []byte) error {
	s := strings.TrimSuffix(strings.Trim(strings.TrimSpace(string(raw)), `"`), "%")
	if f, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil {
		*n = flexScore{V: f, OK: true}
		return nil
	}
	*n = flexScore{}
	return nil
}

func (n flexScore) ptr() *float64 {
	if !n.OK {
		return nil
	}
	v := n.V
	return &v
}

// unwrap returns the value under "data" when raw is {"data": ...}, else raw.
func unwrap(raw json.RawMessage) json.RawMessage {
	t := bytes.TrimSpace(raw)
	if len(t) == 0 || t[0] != '{' {
		return t
	}
	var o struct {
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(t, &o) == nil && len(o.Data) > 0 {
		return o.Data
	}
	return t
}

// localLayouts are the zone-less forms of a Bazarr time (the C-locale %x %X
// form is first).
var localLayouts = []string{"01/02/06 15:04:05", "01/02/2006 15:04:05", "2006-01-02 15:04:05", "2006-01-02T15:04:05"}

// parseLocal reads a Bazarr time. A string with a zone (RFC 3339) is taken as
// it is; one without is read in loc.
func parseLocal(s string, loc *time.Location) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC()
	}
	for _, l := range localLayouts {
		if t, err := time.ParseInLocation(l, s, loc); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

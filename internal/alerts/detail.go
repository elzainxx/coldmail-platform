package alerts

import (
	"math"
	"reflect"
	"sort"
	"strings"
	"unicode/utf8"
)

// WHAT LEAVES THE PROCESS IN AN ALERT'S DETAIL. An alert's detail is for counts, ids and durations, and the webhook is outside the platform's walls, so the detail is filtered on the way out by what a value IS,
// not by what its caller meant: only these survive,
//
//   - a number (any integer or float kind, a float only when it is finite), or a bool;
//   - a string of at most MaxDetailString characters that is valid UTF-8;
//   - a flat list (slice or array, not of bytes) of at most MaxDetailList of the three above.
//
// Everything else is DROPPED and COUNTED (Stats.DetailDropped): nil, a map, a struct, a pointer, a nested list, a byte slice, a longer string, a longer list. So a record, a page of rows, a request, an error
// value or a buffer handed over by mistake never reaches the receiver. At most MaxDetailEntries entries survive (the first by key order), and a key must be 1 to MaxDetailKey characters. A caller that wants
// a duration sends seconds as a number; a time as an RFC 3339 string.
const (
	MaxDetailEntries = 20
	MaxDetailKey     = 64
	MaxDetailString  = 200
	MaxDetailList    = 20
)

// sanitizeDetail returns the surviving entries of in (never nil) and how many entries were dropped.
func sanitizeDetail(in map[string]any) (map[string]any, int) {
	out := make(map[string]any, len(in))
	if len(in) == 0 {
		return out, 0
	}
	keys := make([]string, 0, len(in))
	for k := range in {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	dropped := 0
	for _, k := range keys {
		if n := utf8.RuneCountInString(k); k == "" || n > MaxDetailKey || !utf8.ValidString(k) || len(out) >= MaxDetailEntries {
			dropped++
			continue
		}
		v, ok := cleanValue(in[k])
		if !ok {
			dropped++
			continue
		}
		out[k] = v
	}
	return out, dropped
}

// cleanValue returns the value in a form the JSON encoder cannot fail on, or false.
func cleanValue(v any) (any, bool) {
	if v == nil {
		return nil, false
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Slice, reflect.Array:
		if rv.Type().Elem().Kind() == reflect.Uint8 || rv.Len() > MaxDetailList {
			return nil, false // bytes are a buffer, not a list of numbers
		}
		list := make([]any, 0, rv.Len())
		for i := 0; i < rv.Len(); i++ {
			e := rv.Index(i)
			if e.Kind() == reflect.Interface {
				if e.IsNil() {
					return nil, false
				}
				e = e.Elem()
			}
			s, ok := cleanScalar(e)
			if !ok {
				return nil, false // nested, structured or a value that is not allowed: the whole list goes
			}
			list = append(list, s)
		}
		return list, true
	}
	return cleanScalar(rv)
}

func cleanScalar(rv reflect.Value) (any, bool) {
	switch rv.Kind() {
	case reflect.Bool:
		return rv.Bool(), true
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return rv.Int(), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return rv.Uint(), true
	case reflect.Float32, reflect.Float64:
		f := rv.Float()
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return nil, false
		}
		return f, true
	case reflect.String:
		s := rv.String()
		if !utf8.ValidString(s) || utf8.RuneCountInString(s) > MaxDetailString {
			return nil, false
		}
		return s, true
	}
	return nil, false
}

// oneLine makes s fit on one log or summary line: every control character becomes a space, runs of spaces collapse, the ends are trimmed, invalid UTF-8 becomes U+FFFD, and more than max characters is cut
// and ends in "...".
func oneLine(s string, max int) string {
	s = strings.ToValidUTF8(s, "�")
	var b strings.Builder
	space := true // leading space is dropped
	n := 0
	for _, r := range s {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0xa0) || r == 0x2028 || r == 0x2029 {
			r = ' '
		}
		if r == ' ' {
			if space {
				continue
			}
			space = true
		} else {
			space = false
		}
		if n == max {
			return strings.TrimRight(b.String(), " ") + "..."
		}
		b.WriteRune(r)
		n++
	}
	return strings.TrimRight(b.String(), " ")
}

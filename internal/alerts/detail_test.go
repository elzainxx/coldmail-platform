package alerts

import (
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"
)

// The detail filter: what survives, what is dropped (and counted), and the bounds. Every rule has the nearest value that passes beside the one that does not.

type namedString string
type namedInt int

func TestSanitizeDetail_KeepsOnlyNumbersBoolsShortStringsAndFlatLists(t *testing.T) {
	long := strings.Repeat("x", MaxDetailString+1)
	fit := strings.Repeat("x", MaxDetailString)
	in := map[string]any{
		"int": 3, "int64": int64(-4), "uint8": uint8(9), "float": 1.5, "bool": true, "string": "hello", "fit": fit,
		"named_string": namedString("n"), "named_int": namedInt(7),
		"ints": []int{1, 2, 3}, "strings": []string{"a", "b"}, "mixed": []any{1, "a", true}, "array": [2]int{4, 5}, "empty_list": []string{},
		"duration": 2 * time.Second, // an int64 kind: a number of nanoseconds, said in the doc comment

		// the drops
		"nil": nil, "map": map[string]any{"a": 1}, "struct": struct{ A int }{1}, "pointer": new(int), "error": errors.New("boom"), "time": time.Unix(0, 0),
		"too_long": long, "bytes": []byte("secret-bytes"), "byte_array": [3]byte{1, 2, 3}, "nested": []any{[]int{1}}, "list_of_maps": []any{map[string]any{}},
		"list_with_nil": []any{1, nil}, "long_list": make([]int, MaxDetailList+1), "nan": math.NaN(), "inf": math.Inf(1), "bad_utf8": "a\xffb", "func": func() {},
		"chan": make(chan int),
	}
	out, dropped := sanitizeDetail(in)
	for _, k := range []string{"int", "int64", "uint8", "float", "bool", "string", "fit", "named_string", "named_int", "ints", "strings", "mixed", "array", "empty_list", "duration"} {
		if _, ok := out[k]; !ok {
			t.Errorf("%s was dropped, want kept", k)
		}
	}
	for _, k := range []string{"nil", "map", "struct", "pointer", "error", "time", "too_long", "bytes", "byte_array", "nested", "list_of_maps", "list_with_nil", "long_list", "nan", "inf", "bad_utf8", "func", "chan"} {
		if _, ok := out[k]; ok {
			t.Errorf("%s was kept (%v), want dropped", k, out[k])
		}
	}
	if want := 18; dropped != want {
		t.Errorf("dropped = %d, want %d", dropped, want)
	}
	if len(out) != len(in)-18 {
		t.Errorf("%d entries kept of %d", len(out), len(in))
	}
	// the values keep their value
	if out["int"] != int64(3) || out["float"] != 1.5 || out["bool"] != true || out["string"] != "hello" || out["named_string"] != "n" || out["named_int"] != int64(7) || out["uint8"] != uint64(9) {
		t.Errorf("scalars changed: %v", out)
	}
	if !reflect.DeepEqual(out["ints"], []any{int64(1), int64(2), int64(3)}) || !reflect.DeepEqual(out["mixed"], []any{int64(1), "a", true}) {
		t.Errorf("lists changed: %v %v", out["ints"], out["mixed"])
	}
}

func TestSanitizeDetail_TheBoundsAndTheKeys(t *testing.T) {
	// the control side of the string bound is the "fit" entry above; here the list bound and the entry bound
	if out, d := sanitizeDetail(map[string]any{"list": make([]int, MaxDetailList)}); d != 0 || len(out) != 1 {
		t.Errorf("a list of exactly %d was dropped: %v, %d", MaxDetailList, out, d)
	}
	big := map[string]any{}
	for i := 0; i < MaxDetailEntries+5; i++ {
		big[string(rune('a'+i))] = i
	}
	out, d := sanitizeDetail(big)
	if len(out) != MaxDetailEntries || d != 5 {
		t.Errorf("%d entries kept, %d dropped; want %d and 5", len(out), d, MaxDetailEntries)
	}
	for i := 0; i < MaxDetailEntries; i++ { // the first by key order are the ones that stay
		if _, ok := out[string(rune('a'+i))]; !ok {
			t.Errorf("key %q was dropped though it is among the first %d", string(rune('a'+i)), MaxDetailEntries)
		}
	}
	// keys
	out, d = sanitizeDetail(map[string]any{"": 1, strings.Repeat("k", MaxDetailKey+1): 2, strings.Repeat("k", MaxDetailKey): 3, "ok": 4, "bad\xff": 5})
	if len(out) != 2 || d != 3 {
		t.Errorf("keys: kept %v, dropped %d; want the 64-character key and `ok`, and 3 dropped", out, d)
	}
	// nothing in, an empty (not nil) object out: the body says {} and never null
	if out, d := sanitizeDetail(nil); out == nil || len(out) != 0 || d != 0 {
		t.Errorf("a nil detail came out as %v, %d", out, d)
	}
}

func TestOneLine_FitsAStringOnOneLine(t *testing.T) {
	cases := []struct {
		in   string
		max  int
		want string
	}{
		{"plain", 10, "plain"},
		{"  trimmed  ", 20, "trimmed"},
		{"a\nb\r\nc\td", 20, "a b c d"},
		{"a    b", 20, "a b"},
		{"a b c", 20, "a b c"},
		{"a\u0085b c", 20, "a b c"},
		{"abcdefghij", 10, "abcdefghij"},
		{"abcdefghijk", 10, "abcdefghij..."},
		{"abcdefghi jk", 10, "abcdefghi..."},
		{"a\xffb", 10, "a�b"},
		{"", 10, ""},
		{"\n\n", 10, ""},
	}
	for _, c := range cases {
		if got := oneLine(c.in, c.max); got != c.want {
			t.Errorf("oneLine(%q, %d) = %q, want %q", c.in, c.max, got, c.want)
		}
	}
}

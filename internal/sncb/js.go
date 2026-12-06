package sncb

// Output must match the original JavaScript CLI byte for byte, so a few JavaScript semantics are
// reproduced here: JSON.stringify formatting, Number() parsing, Math.round, String.prototype.trim and
// the property order of objects parsed by JSON.parse.

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// marshal is json.Marshal without HTML escaping (JSON.stringify leaves <, > and & alone).
func marshal(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return unescapeLineSeparators(bytes.TrimSuffix(b.Bytes(), []byte("\n"))), nil
}

// writeJSON writes v as JSON.stringify(v, null, indent) followed by a newline.
func writeJSON(w io.Writer, v any, indent string) error {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", indent)
	if err := enc.Encode(v); err != nil {
		return err
	}
	_, err := w.Write(unescapeLineSeparators(b.Bytes()))
	return err
}

// unescapeLineSeparators undoes encoding/json's \u2028 and \u2029 escapes, which JSON.stringify writes
// literally. An escape counts only after an even run of backslashes (else the backslash is escaped).
func unescapeLineSeparators(b []byte) []byte {
	if !bytes.Contains(b, []byte(`\u202`)) {
		return b
	}
	out := make([]byte, 0, len(b))
	for i := 0; i < len(b); i++ {
		if b[i] == '\\' && i+1 < len(b) && b[i+1] == '\\' {
			out = append(out, b[i], b[i+1])
			i++
			continue
		}
		if b[i] == '\\' && i+5 < len(b) && string(b[i+1:i+5]) == "u202" && (b[i+5] == '8' || b[i+5] == '9') {
			out = append(out, string(rune(0x2020+int(b[i+5]-'0')))...)
			i += 5
			continue
		}
		out = append(out, b[i])
	}
	return out
}

// stringify is JSON.stringify(v) for values used inside messages.
func stringify(v any) string {
	b, err := marshal(v)
	if err != nil {
		return "null"
	}
	return string(b)
}

// numString is String(n): encoding/json formats floats with JavaScript's rules.
func numString(n float64) string { return stringify(n) }

// KV and Obj give an object an explicit key order (JSON.stringify keeps insertion order).
type KV struct {
	Key   string
	Value any
}

type Obj []KV

func (o Obj) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, kv := range o {
		if i > 0 {
			b.WriteByte(',')
		}
		k, _ := marshal(kv.Key)
		b.Write(k)
		b.WriteByte(':')
		v, err := marshal(kv.Value)
		if err != nil {
			return nil, err
		}
		b.Write(v)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

func (o Obj) Get(key string) (any, bool) {
	for _, kv := range o {
		if kv.Key == key {
			return kv.Value, true
		}
	}
	return nil, false
}

// Nullable is a number that may be absent (omitted) or present as null.
type Nullable struct {
	Set   bool
	Value *float64
}

func (n Nullable) IsZero() bool { return !n.Set }

func (n Nullable) MarshalJSON() ([]byte, error) {
	// JSON.stringify writes a non-finite number as null.
	if n.Value == nil || math.IsInf(*n.Value, 0) || math.IsNaN(*n.Value) {
		return []byte("null"), nil
	}
	return marshal(*n.Value)
}

func ptr[T any](v T) *T { return &v }

// jsRound is Math.round: halves round toward +Infinity. Never returns -0. Comparing the fraction
// avoids x + 0.5 rounding across an integer (0.49999999999999994 stays 0).
func jsRound(x float64) float64 {
	r := math.Floor(x)
	if x-r >= 0.5 {
		r++
	}
	return r + 0
}

func floorDiv(a, b int64) int64 {
	q := a / b
	if (a%b != 0) && ((a < 0) != (b < 0)) {
		q--
	}
	return q
}

// isJSSpace is JavaScript's \s: Unicode white space plus BOM, but not U+0085.
func isJSSpace(r rune) bool { return r == '\uFEFF' || (r != 0x85 && unicode.IsSpace(r)) }

// jsTrim is String.prototype.trim.
func jsTrim(s string) string { return strings.TrimFunc(s, isJSSpace) }

var decimalNumber = regexp.MustCompile(`^[+-]?(\d+\.?\d*|\.\d+)([eE][+-]?\d+)?$`)

// jsNumber is Number(string), with -0 read as 0 (JSON.stringify and String print -0 as 0).
func jsNumber(s string) float64 { return parseNumber(s) + 0 }

func parseNumber(s string) float64 {
	s = jsTrim(s)
	switch s {
	case "":
		return 0
	case "Infinity", "+Infinity":
		return math.Inf(1)
	case "-Infinity":
		return math.Inf(-1)
	}
	if len(s) > 2 && s[0] == '0' {
		base := map[byte]int{'x': 16, 'X': 16, 'o': 8, 'O': 8, 'b': 2, 'B': 2}[s[1]]
		if base != 0 {
			if strings.ContainsAny(s[2:], "_+-") {
				return math.NaN()
			}
			n, ok := new(big.Int).SetString(s[2:], base)
			if !ok {
				return math.NaN()
			}
			f, _ := new(big.Float).SetInt(n).Float64()
			return f
		}
	}
	if !decimalNumber.MatchString(s) {
		return math.NaN()
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		return math.NaN()
	}
	return f
}

func isInteger(f float64) bool { return !math.IsInf(f, 0) && !math.IsNaN(f) && f == math.Trunc(f) }

// nonFinite is a parsed number JSON.parse reads as ±Infinity: still a number, written back as null.
type nonFinite float64

func (nonFinite) MarshalJSON() ([]byte, error) { return []byte("null"), nil }

// jsObject is an object from JSON.parse with JavaScript's key order: array-index keys ascending, then
// the other keys in first-seen order; a repeated key keeps its place and takes the last value.
type jsObject struct {
	keys   []string
	values map[string]any
}

func (o *jsObject) get(key string) (any, bool) {
	v, ok := o.values[key]
	return v, ok
}

func (o *jsObject) MarshalJSON() ([]byte, error) {
	obj := make(Obj, len(o.keys))
	for i, k := range o.keys {
		obj[i] = KV{k, o.values[k]}
	}
	return obj.MarshalJSON()
}

func arrayIndex(key string) (uint64, bool) {
	if key == "" || (len(key) > 1 && key[0] == '0') {
		return 0, false
	}
	n, err := strconv.ParseUint(key, 10, 32)
	return n, err == nil && n < math.MaxUint32
}

// parseJSON is JSON.parse: objects become *jsObject, numbers float64, arrays []any.
func parseJSON(text string) (any, error) {
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	v, err := decodeValue(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("unexpected data after JSON value")
	}
	return v, nil
}

func decodeValue(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case json.Delim:
		if t == '[' {
			list := []any{}
			for dec.More() {
				v, err := decodeValue(dec)
				if err != nil {
					return nil, err
				}
				list = append(list, v)
			}
			_, err := dec.Token()
			return list, err
		}
		obj := &jsObject{values: map[string]any{}}
		for dec.More() {
			kt, err := dec.Token()
			if err != nil {
				return nil, err
			}
			key := kt.(string)
			v, err := decodeValue(dec)
			if err != nil {
				return nil, err
			}
			if _, seen := obj.values[key]; !seen {
				obj.keys = append(obj.keys, key)
			}
			obj.values[key] = v
		}
		if _, err := dec.Token(); err != nil {
			return nil, err
		}
		slices.SortStableFunc(obj.keys, func(a, b string) int {
			ia, aok := arrayIndex(a)
			ib, bok := arrayIndex(b)
			switch {
			case aok && bok:
				return cmpUint(ia, ib)
			case aok:
				return -1
			case bok:
				return 1
			}
			return 0
		})
		return obj, nil
	case json.Number:
		// JSON.parse reads 1e400 as Infinity and -0 as a zero that prints as 0.
		f, err := strconv.ParseFloat(string(t), 64)
		if err != nil && !errors.Is(err, strconv.ErrRange) {
			return nil, err
		}
		if math.IsInf(f, 0) {
			return nonFinite(f), nil
		}
		return f + 0, nil
	default:
		return t, nil
	}
}

func cmpUint(a, b uint64) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

// truthy is JavaScript truthiness for parsed JSON values.
func truthy(v any) bool {
	switch t := v.(type) {
	case nil:
		return false
	case bool:
		return t
	case float64:
		return t != 0 && !math.IsNaN(t)
	case string:
		return t != ""
	}
	return true
}

// field reads obj?.key?.key... from a parsed JSON value; ok is false when undefined.
func field(v any, keys ...string) (any, bool) {
	for _, key := range keys {
		o, isObj := v.(*jsObject)
		if !isObj {
			return nil, false
		}
		var ok bool
		if v, ok = o.get(key); !ok {
			return nil, false
		}
	}
	return v, true
}

// orderedSet keeps first-insertion order, like a JavaScript Set.
type orderedSet struct {
	list []string
	has  map[string]bool
}

func newSet() *orderedSet { return &orderedSet{list: []string{}, has: map[string]bool{}} }

func (s *orderedSet) add(v string) {
	if !s.has[v] {
		s.has[v] = true
		s.list = append(s.list, v)
	}
}

func (s *orderedSet) size() int { return len(s.list) }

func (s *orderedSet) values() []string { return append([]string{}, s.list...) }

func dedupe(list []string) []string {
	s := newSet()
	for _, v := range list {
		s.add(v)
	}
	return s.values()
}

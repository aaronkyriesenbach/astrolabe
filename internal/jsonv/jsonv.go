package jsonv

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
)

type Value interface {
	isValue()
}

type Null struct{}

type Bool bool

type Number float64

type String string

type Array []Value

type Object map[string]Value

func (Null) isValue()   {}
func (Bool) isValue()   {}
func (Number) isValue() {}
func (String) isValue() {}
func (Array) isValue()  {}
func (Object) isValue() {}

func Parse(data []byte) (Value, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	v, err := decode(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("unexpected trailing data")
	}
	return v, nil
}

func decode(dec *json.Decoder) (Value, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	return decodeToken(dec, tok)
}

func decodeToken(dec *json.Decoder, tok json.Token) (Value, error) {
	switch t := tok.(type) {
	case nil:
		return Null{}, nil
	case bool:
		return Bool(t), nil
	case string:
		return String(t), nil
	case json.Number:
		f, err := t.Float64()
		if err != nil {
			return nil, err
		}
		return Number(f), nil
	case json.Delim:
		switch t {
		case '[':
			arr := Array{}
			for dec.More() {
				item, err := decode(dec)
				if err != nil {
					return nil, err
				}
				arr = append(arr, item)
			}
			if _, err := dec.Token(); err != nil {
				return nil, err
			}
			return arr, nil
		case '{':
			obj := Object{}
			for dec.More() {
				keyTok, err := dec.Token()
				if err != nil {
					return nil, err
				}
				key, ok := keyTok.(string)
				if !ok {
					return nil, fmt.Errorf("unexpected object key %v", keyTok)
				}
				item, err := decode(dec)
				if err != nil {
					return nil, err
				}
				obj[key] = item
			}
			if _, err := dec.Token(); err != nil {
				return nil, err
			}
			return obj, nil
		}
	}
	return nil, fmt.Errorf("unexpected token %v", tok)
}

func Marshal(v Value) []byte {
	var b bytes.Buffer
	write(&b, v)
	return b.Bytes()
}

func MarshalIndent(v Value) []byte {
	raw := Marshal(v)
	var out bytes.Buffer
	if err := json.Indent(&out, raw, "", "  "); err != nil {
		return raw
	}
	return out.Bytes()
}

func write(b *bytes.Buffer, v Value) {
	switch t := v.(type) {
	case nil:
		b.WriteString("null")
	case Null:
		b.WriteString("null")
	case Bool:
		b.WriteString(strconv.FormatBool(bool(t)))
	case Number:
		b.WriteString(formatNumber(float64(t)))
	case String:
		enc, _ := json.Marshal(string(t))
		b.Write(enc)
	case Array:
		b.WriteByte('[')
		for i, item := range t {
			if i > 0 {
				b.WriteByte(',')
			}
			write(b, item)
		}
		b.WriteByte(']')
	case Object:
		keys := Keys(t)
		b.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				b.WriteByte(',')
			}
			enc, _ := json.Marshal(k)
			b.Write(enc)
			b.WriteByte(':')
			write(b, t[k])
		}
		b.WriteByte('}')
	}
}

func formatNumber(f float64) string {
	if f == math.Trunc(f) && math.Abs(f) < 1e15 {
		return strconv.FormatInt(int64(f), 10)
	}
	return strconv.FormatFloat(f, 'g', -1, 64)
}

func Keys(o Object) []string {
	keys := make([]string, 0, len(o))
	for k := range o {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func Equal(a, b Value) bool {
	switch x := a.(type) {
	case nil, Null:
		_, isNull := b.(Null)
		return b == nil || isNull
	case Bool:
		y, ok := b.(Bool)
		return ok && x == y
	case Number:
		y, ok := b.(Number)
		return ok && x == y
	case String:
		y, ok := b.(String)
		return ok && x == y
	case Array:
		y, ok := b.(Array)
		if !ok || len(x) != len(y) {
			return false
		}
		for i := range x {
			if !Equal(x[i], y[i]) {
				return false
			}
		}
		return true
	case Object:
		y, ok := b.(Object)
		if !ok || len(x) != len(y) {
			return false
		}
		for k, xv := range x {
			yv, present := y[k]
			if !present || !Equal(xv, yv) {
				return false
			}
		}
		return true
	}
	return false
}

func IsNull(v Value) bool {
	if v == nil {
		return true
	}
	_, ok := v.(Null)
	return ok
}

func Subset(want, have Value) bool {
	switch w := want.(type) {
	case nil, Null:
		return IsNull(have)
	case Object:
		h, ok := have.(Object)
		if !ok {
			return false
		}
		for k, wv := range w {
			hv, present := h[k]
			if !present {
				if IsNull(wv) {
					continue
				}
				return false
			}
			if !Subset(wv, hv) {
				return false
			}
		}
		return true
	case Array:
		h, ok := have.(Array)
		if !ok || len(w) != len(h) {
			return false
		}
		for i := range w {
			if !Subset(w[i], h[i]) {
				return false
			}
		}
		return true
	default:
		return Equal(want, have)
	}
}

func DiffKeys(want, have Object) []string {
	var out []string
	for _, k := range Keys(want) {
		hv, present := have[k]
		if !present {
			if IsNull(want[k]) {
				continue
			}
			out = append(out, k)
			continue
		}
		if !Subset(want[k], hv) {
			out = append(out, k)
		}
	}
	return out
}

func Merge(base, over Value) Value {
	bo, bok := base.(Object)
	oo, ook := over.(Object)
	if !bok || !ook {
		return Clone(over)
	}
	out := Object{}
	for k, v := range bo {
		out[k] = Clone(v)
	}
	for k, v := range oo {
		if existing, present := out[k]; present {
			out[k] = Merge(existing, v)
			continue
		}
		out[k] = Clone(v)
	}
	return out
}

func Clone(v Value) Value {
	switch t := v.(type) {
	case Array:
		out := make(Array, len(t))
		for i, item := range t {
			out[i] = Clone(item)
		}
		return out
	case Object:
		out := make(Object, len(t))
		for k, item := range t {
			out[k] = Clone(item)
		}
		return out
	default:
		return v
	}
}

func Transform(v Value, path string, fn func(path string, v Value) (Value, bool, error)) (Value, error) {
	if replaced, done, err := fn(path, v); err != nil || done {
		return replaced, err
	}
	switch t := v.(type) {
	case Array:
		out := make(Array, len(t))
		for i, item := range t {
			res, err := Transform(item, fmt.Sprintf("%s[%d]", path, i), fn)
			if err != nil {
				return nil, err
			}
			out[i] = res
		}
		return out, nil
	case Object:
		out := make(Object, len(t))
		for _, k := range Keys(t) {
			child := k
			if path != "" {
				child = path + "." + k
			}
			res, err := Transform(t[k], child, fn)
			if err != nil {
				return nil, err
			}
			out[k] = res
		}
		return out, nil
	default:
		return v, nil
	}
}

func Get(v Value, path ...string) (Value, bool) {
	cur := v
	for _, p := range path {
		obj, ok := cur.(Object)
		if !ok {
			return nil, false
		}
		next, present := obj[p]
		if !present {
			return nil, false
		}
		cur = next
	}
	return cur, true
}

func Set(o Object, path []string, v Value) {
	cur := o
	for i, p := range path {
		if i == len(path)-1 {
			cur[p] = v
			return
		}
		next, ok := cur[p].(Object)
		if !ok {
			next = Object{}
			cur[p] = next
		}
		cur = next
	}
}

func Delete(o Object, path []string) {
	cur := o
	for i, p := range path {
		if i == len(path)-1 {
			delete(cur, p)
			return
		}
		next, ok := cur[p].(Object)
		if !ok {
			return
		}
		cur = next
	}
}

func Strings(v Value) ([]string, bool) {
	arr, ok := v.(Array)
	if !ok {
		return nil, false
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		s, ok := item.(String)
		if !ok {
			return nil, false
		}
		out = append(out, string(s))
	}
	return out, true
}

func FromStrings(items []string) Array {
	out := make(Array, len(items))
	for i, s := range items {
		out[i] = String(s)
	}
	return out
}

func Redact(v Value, secretPaths map[string]bool) Value {
	res, _ := Transform(v, "", func(path string, val Value) (Value, bool, error) {
		if secretPaths[path] {
			return String("***"), true, nil
		}
		return val, false, nil
	})
	return res
}

func Describe(v Value) string {
	return strings.TrimSpace(string(Marshal(v)))
}

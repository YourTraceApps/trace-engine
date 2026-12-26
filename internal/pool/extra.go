package pool

import (
	"bytes"
	"encoding/json"
	"reflect"
	"sort"
	"strings"
	"sync"
)

// withExtra is v's JSON object with extra's members added after its own.
// A member named like one of v's fields is left out: v's own stays.
func withExtra(v any, extra Extra) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil || len(extra) == 0 {
		return b, err
	}
	known := fieldNames(reflect.TypeOf(v))
	keys := make([]string, 0, len(extra))
	for k, raw := range extra {
		if len(raw) > 0 && !known.has(k) {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 || len(b) < 2 || b[len(b)-1] != '}' {
		return b, nil
	}
	sort.Strings(keys)
	out := bytes.NewBuffer(b[:len(b)-1])
	for _, k := range keys {
		if out.Len() > 1 {
			out.WriteByte(',')
		}
		name, err := json.Marshal(k)
		if err != nil {
			return nil, err
		}
		out.Write(name)
		out.WriteByte(':')
		out.Write(extra[k])
	}
	out.WriteByte('}')
	return out.Bytes(), nil
}

// extraOf is the members of JSON object b that v's type has no field for,
// or nil when there are none. b was already decoded into v, so it is an
// object.
func extraOf(b []byte, v any) Extra {
	var all map[string]json.RawMessage
	if json.Unmarshal(b, &all) != nil {
		return nil
	}
	known := fieldNames(reflect.TypeOf(v))
	var out Extra
	for k, raw := range all {
		if known.has(k) || string(raw) == "null" {
			continue
		}
		if out == nil {
			out = Extra{}
		}
		out[k] = raw
	}
	return out
}

// names is the JSON names of a struct's fields. encoding/json matches them
// without regard to case, so has does too.
type names []string

func (n names) has(key string) bool {
	for _, name := range n {
		if strings.EqualFold(name, key) {
			return true
		}
	}
	return false
}

var namesOf sync.Map // reflect.Type -> names

func fieldNames(t reflect.Type) names {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if v, ok := namesOf.Load(t); ok {
		return v.(names)
	}
	var out names
	if t.Kind() == reflect.Struct {
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			if !f.IsExported() {
				continue
			}
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			switch name {
			case "-":
				continue
			case "":
				name = f.Name
			}
			out = append(out, name)
		}
	}
	namesOf.Store(t, out)
	return out
}

// Decode reads one of e's members into v, reporting whether it was there
// and could be read.
func (e Extra) Decode(key string, v any) bool {
	raw, ok := e[key]
	return ok && json.Unmarshal(raw, v) == nil
}

// NewExtra is an Extra with one member, v as JSON; nil if v cannot be
// written.
func NewExtra(key string, v any) Extra {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return Extra{key: raw}
}

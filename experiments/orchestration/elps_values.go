package orchestration

import (
	"fmt"
	"math"
	"reflect"
	"unicode/utf8"

	"github.com/luthersystems/elps/lisp"
)

const maxSafeInt = 9007199254740991

func invalidRequestf(format string, v ...any) error {
	return &ProtocolError{"invalid-request", fmt.Sprintf(format, v...)}
}

func toGoValue(v *lisp.LVal) (any, error) {
	return goValueIn(v, make(map[container]bool))
}

func goValueIn(v *lisp.LVal, visiting map[container]bool) (any, error) {
	switch v {
	case lisp.Bool(true):
		return true, nil
	case lisp.Bool(false):
		return false, nil
	}
	if v.IsNil() {
		return nil, nil
	}
	switch v.Type {
	case lisp.LInt:
		return elpsNumber(float64(v.Int))
	case lisp.LFloat:
		return elpsNumber(v.Float)
	case lisp.LString:
		if utf8.ValidString(v.Str) {
			return v.Str, nil
		}
	case lisp.LSortMap:
		return goObject(v, visiting)
	case lisp.LArray:
		cells, ok := v.SeqCells()
		if ok {
			return goVector(cells, visiting)
		}
	}
	return nil, invalidRequestf("value of type %s cannot cross the boundary", v.Type)
}

func elpsNumber(f float64) (float64, error) {
	if math.IsNaN(f) || math.Abs(f) > maxSafeInt {
		return 0, invalidRequestf("number is outside the finite safe range")
	}
	if f == 0 {
		return 0, nil
	}
	return f, nil
}

func goObject(v *lisp.LVal, visiting map[container]bool) (any, error) {
	key := container{ptr: reflect.ValueOf(v.Native).Pointer(), len: -1}
	if visiting[key] {
		return nil, invalidRequestf("cyclic sorted-map")
	}
	visiting[key] = true
	defer delete(visiting, key)
	pairs := v.MapEntries()
	if err := lisp.GoError(pairs); err != nil {
		return nil, invalidRequestf("sorted-map entries: %v", err)
	}
	out := make(map[string]any, len(pairs.Cells))
	for _, pair := range pairs.Cells {
		k := pair.Cells[0]
		if k.Type != lisp.LString || !utf8.ValidString(k.Str) {
			return nil, invalidRequestf("sorted-map keys must be Unicode strings")
		}
		item, err := goValueIn(pair.Cells[1], visiting)
		if err != nil {
			return nil, err
		}
		out[k.Str] = item
	}
	return out, nil
}

func goVector(cells []*lisp.LVal, visiting map[container]bool) (any, error) {
	key := container{ptr: reflect.ValueOf(cells).Pointer(), len: len(cells)}
	if visiting[key] {
		return nil, invalidRequestf("cyclic vector")
	}
	visiting[key] = true
	defer delete(visiting, key)
	out := make([]any, len(cells))
	for i, item := range cells {
		v, err := goValueIn(item, visiting)
		if err != nil {
			return nil, err
		}
		out[i] = v
	}
	return out, nil
}

func toLispValue(v any) (*lisp.LVal, error) {
	switch x := v.(type) {
	case nil:
		return lisp.Nil(), nil
	case bool:
		return lisp.Bool(x), nil
	case string:
		return lisp.String(x), nil
	case float64:
		if x == math.Trunc(x) && float64(int(x)) == x {
			return lisp.SharedInt(int(x)), nil
		}
		return lisp.Float(x), nil
	case []any:
		cells := make([]*lisp.LVal, len(x))
		for i, item := range x {
			v, err := toLispValue(item)
			if err != nil {
				return nil, err
			}
			cells[i] = v
		}
		return lisp.Vector(cells), nil
	case map[string]any:
		m := lisp.SortedMapSized(len(x))
		for k, item := range x {
			v, err := toLispValue(item)
			if err != nil {
				return nil, err
			}
			if err := lisp.GoError(m.MapSetString(k, v)); err != nil {
				return nil, err
			}
		}
		return m, nil
	default:
		return nil, invalidRequestf("value of type %T cannot cross the boundary", v)
	}
}

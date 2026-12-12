package orchestration

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"unicode/utf8"
)

type ProtocolError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *ProtocolError) Error() string { return e.Code + ": " + e.Message }

type Result struct {
	Value any
	Error *ProtocolError
}

func (r Result) MarshalJSON() ([]byte, error) {
	if r.Error != nil {
		return json.Marshal(map[string]any{"ok": false, "error": r.Error})
	}
	return json.Marshal(map[string]any{"ok": true, "value": r.Value})
}

func (r Result) clone() Result {
	if r.Error != nil {
		e := *r.Error
		return Result{Error: &e}
	}
	return Result{Value: cloneValue(r.Value)}
}

func cloneValue(v any) any {
	out, err := copyValue(v, nil)
	if err != nil {
		panic(err)
	}
	return out
}

type container struct {
	ptr uintptr
	len int
}

func copyValue(v any, visiting map[container]bool) (any, error) {
	switch x := v.(type) {
	case nil, bool:
		return x, nil
	case string:
		if utf8.ValidString(x) {
			return x, nil
		}
	case int:
		return copyValue(float64(x), visiting)
	case float64:
		if !math.IsNaN(x) && math.Abs(x) <= 9007199254740991 {
			if x == 0 {
				return float64(0), nil
			}
			return x, nil
		}
	case map[string]any:
		if x == nil {
			break
		}
		if visiting != nil {
			key := container{ptr: reflect.ValueOf(x).Pointer(), len: -1}
			if visiting[key] {
				return nil, fmt.Errorf("cyclic object")
			}
			visiting[key] = true
			defer delete(visiting, key)
		}
		out := make(map[string]any, len(x))
		for k, item := range x {
			if !utf8.ValidString(k) {
				return nil, fmt.Errorf("invalid UTF-8 object key")
			}
			item, err := copyValue(item, visiting)
			if err != nil {
				return nil, err
			}
			out[k] = item
		}
		return out, nil
	case []any:
		if x == nil {
			break
		}
		if visiting != nil {
			key := container{ptr: reflect.ValueOf(x).Pointer(), len: len(x)}
			if visiting[key] {
				return nil, fmt.Errorf("cyclic array")
			}
			visiting[key] = true
			defer delete(visiting, key)
		}
		out := make([]any, len(x))
		for i, item := range x {
			item, err := copyValue(item, visiting)
			if err != nil {
				return nil, err
			}
			out[i] = item
		}
		return out, nil
	}
	return nil, fmt.Errorf("invalid JSON value of type %T", v)
}

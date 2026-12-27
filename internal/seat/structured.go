package seat

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"

	"github.com/ckanner/flywheel/internal/task"
)

// The same closed shape drives the official client and the decoder. Optional
// values are explicit empty strings or arrays, never missing keys or nulls.
func Schema[T any]() []byte { return task.JSON(shape(reflect.TypeFor[T]())) }
func shape(t reflect.Type) map[string]any {
	switch t.Kind() {
	case reflect.String:
		return map[string]any{"type": "string"}
	case reflect.Int:
		return map[string]any{"type": "integer"}
	case reflect.Bool:
		return map[string]any{"type": "boolean"}
	case reflect.Slice:
		return map[string]any{"type": "array", "items": shape(t.Elem())}
	case reflect.Struct:
		fields := map[string]any{}
		keys := []string{}
		for f := range t.Fields() {
			name := fieldName(f)
			keys = append(keys, name)
			fields[name] = shape(f.Type)
		}
		return map[string]any{"type": "object", "properties": fields, "required": keys, "additionalProperties": false}
	}
	panic("unknown reply field " + t.String())
}
func fieldName(f reflect.StructField) string {
	key, _, _ := strings.Cut(f.Tag.Get("json"), ",")
	if key == "" {
		return f.Name
	}
	return key
}
func DecodeAnswer[T any](raw []byte) (T, error) {
	var v T
	if err := task.DecodeInput(raw, &v); err != nil {
		return v, err
	}
	var tree any
	if e := json.Unmarshal(raw, &tree); e != nil {
		return v, e
	}
	return v, complete(tree, reflect.TypeFor[T](), "answer")
}
func complete(v any, t reflect.Type, key string) error {
	if v == nil {
		return fmt.Errorf("缺少 %s", key)
	}
	switch t.Kind() {
	case reflect.Struct:
		fields, ok := v.(map[string]any)
		if !ok || len(fields) != t.NumField() {
			return fmt.Errorf("%s 的字段不完整或多余", key)
		}
		for f := range t.Fields() {
			name := fieldName(f)
			if err := complete(fields[name], f.Type, key+"."+name); err != nil {
				return err
			}
		}
	case reflect.Slice:
		a, ok := v.([]any)
		if !ok {
			return fmt.Errorf("%s 需要列表", key)
		}
		for n, x := range a {
			if e := complete(x, t.Elem(), fmt.Sprintf("%s[%d]", key, n)); e != nil {
				return e
			}
		}
	}
	return nil
}

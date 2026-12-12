package reflectutil

import (
	"iter"
	"reflect"
	"strings"
)

// TOMLFields visits tagged fields in declaration order, retaining nil pointers
// so callers can distinguish omitted options from explicit zero values
func TOMLFields(config any) iter.Seq2[string, reflect.Value] {
	return func(yield func(string, reflect.Value) bool) {
		var visit func(reflect.Value, string) bool
		visit = func(value reflect.Value, prefix string) bool {
			for field, option := range value.Fields() {
				name, _, _ := strings.Cut(field.Tag.Get("toml"), ",")
				if !field.IsExported() || name == "" || name == "-" {
					continue
				}
				name = prefix + name
				if option.Kind() == reflect.Struct {
					if !visit(option, name+".") {
						return false
					}
				} else if !yield(name, option) {
					return false
				}
			}
			return true
		}
		visit(reflect.Indirect(reflect.ValueOf(config)), "")
	}
}

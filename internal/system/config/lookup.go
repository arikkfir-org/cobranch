package config

import (
	"encoding"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/kelseyhightower/envconfig"
)

// Lookup answers the value of environment variable name, and whether it is set. A workload reads its configuration
// through the one it is given: the binary's is os.LookupEnv, and a test's its own variables, so that tests which
// configure workloads differently can run at once.
type Lookup func(name string) (string, bool)

// Read fills the fields of spec, a pointer to a struct, from the COBRANCH_ variables that lookup knows. It reads the
// struct as envconfig.Process does, by the same tags and with the same errors, which itself reads only the process's
// environment.
func Read(lookup Lookup, spec any) error {
	return readStruct(lookup, Prefix, reflect.ValueOf(spec).Elem())
}

// readStruct fills the fields of spec from the variables whose names start with prefix. An embedded struct's variables
// start with it too, and another struct's with the field's name after it.
func readStruct(lookup Lookup, prefix string, spec reflect.Value) error {
	for i := range spec.NumField() {
		field, info := spec.Field(i), spec.Type().Field(i)
		var err error
		switch {
		case field.Kind() != reflect.Struct || decodes(field):
			err = readField(lookup, prefix, field, info)
		case info.Anonymous:
			err = readStruct(lookup, prefix, field)
		default:
			err = readStruct(lookup, prefix+"_"+strings.ToUpper(info.Name), field)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// readField fills field, which info describes, from the variable its tag names: with prefix or, unless that is set,
// without. A variable that isn't set leaves the field its default.
func readField(lookup Lookup, prefix string, field reflect.Value, info reflect.StructField) error {
	name := info.Tag.Get("envconfig")
	key := prefix + "_" + name
	value, ok := lookup(key)
	if !ok {
		value, ok = lookup(name)
	}
	if !ok {
		value, ok = info.Tag.Lookup("default")
	}
	if !ok {
		if info.Tag.Get("required") == "true" {
			return fmt.Errorf("required key %s missing value", name)
		}
		return nil
	}
	if err := set(field, value); err != nil {
		return &envconfig.ParseError{KeyName: key, FieldName: info.Name, TypeName: field.Type().String(), Value: value, Err: err}
	}
	return nil
}

// decodes reports whether field reads its value itself.
func decodes(field reflect.Value) bool {
	switch field.Addr().Interface().(type) {
	case envconfig.Decoder, encoding.TextUnmarshaler:
		return true
	}
	return false
}

// set parses value into field, whose type is one the configuration uses. Its errors are unwrapped, for the ParseError
// that names the variable.
func set(field reflect.Value, value string) (err error) {
	switch target := field.Addr().Interface().(type) {
	case envconfig.Decoder:
		err = target.Decode(value)
	case encoding.TextUnmarshaler:
		err = target.UnmarshalText([]byte(value))
	case *string:
		*target = value
	case *[]string:
		*target = []string{}
		if strings.TrimSpace(value) != "" {
			*target = strings.Split(value, ",")
		}
	case *bool:
		*target, err = strconv.ParseBool(value)
	case **bool:
		*target = new(bool)
		**target, err = strconv.ParseBool(value)
	case *int:
		var n int64
		n, err = strconv.ParseInt(value, 0, strconv.IntSize)
		*target = int(n)
	case **int64:
		*target = new(int64)
		**target, err = strconv.ParseInt(value, 0, 64)
	case *time.Duration:
		*target, err = time.ParseDuration(value)
	default:
		err = fmt.Errorf("config reads no %s", field.Type())
	}
	return err //nolint:wrapcheck // See above.
}

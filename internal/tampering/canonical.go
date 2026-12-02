package tampering

import (
	"database/sql/driver"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

type column struct {
	name  string
	index []int
}

var columnCache sync.Map

var sealType = reflect.TypeFor[Seal]()

func columnsOf(rowType reflect.Type) []column {
	if cached, ok := columnCache.Load(rowType); ok {
		return cached.([]column)
	}

	columns := collectColumns(rowType, nil)
	slices.SortFunc(columns, func(a, b column) int {
		return strings.Compare(a.name, b.name)
	})

	columnCache.Store(rowType, columns)
	return columns
}

func collectColumns(rowType reflect.Type, parent []int) []column {
	columns := []column{}

	for idx := range rowType.NumField() {
		field := rowType.Field(idx)
		index := append(slices.Clone(parent), idx)

		if field.Type == sealType || field.Tag.Get("seal") == "-" || !field.IsExported() {
			continue
		}

		if field.Anonymous && field.Type.Kind() == reflect.Struct {
			columns = append(columns, collectColumns(field.Type, index)...)
			continue
		}

		name, _, _ := strings.Cut(field.Tag.Get("db"), ",")
		if name == "-" {
			continue
		} else if name == "" {
			name = strings.ToLower(field.Name)
		}

		columns = append(columns, column{name: name, index: index})
	}

	return columns
}

func Columns(row Sealable) []string {
	columns := columnsOf(reflect.TypeOf(row).Elem())
	names := make([]string, len(columns))

	for idx, column := range columns {
		names[idx] = column.name
	}

	return names
}

func Canonical(row Sealable, only []string) []byte {
	value := reflect.ValueOf(row).Elem()
	encoded := []byte{}

	encoded = appendField(encoded, []byte(row.SealTable()))
	encoded = appendField(encoded, []byte(row.SealID()))

	for _, column := range columnsOf(value.Type()) {
		if only != nil && !slices.Contains(only, column.name) {
			continue
		}

		encoded = appendField(encoded, []byte(column.name))
		encoded = appendValue(encoded, value.FieldByIndex(column.index))
	}

	return encoded
}

func appendField(encoded []byte, data []byte) []byte {
	encoded = binary.BigEndian.AppendUint32(encoded, uint32(len(data)))
	return append(encoded, data...)
}

func appendValue(encoded []byte, value reflect.Value) []byte {
	if value.Kind() == reflect.Pointer {
		if value.IsNil() {
			return append(encoded, 0)
		}

		value = value.Elem()
	}

	return appendField(append(encoded, 1), []byte(stringify(value)))
}

func stringify(value reflect.Value) string {
	if moment, ok := reflect.TypeAssert[time.Time](value); ok {
		return strconv.FormatInt(moment.UnixMicro(), 10)
	}

	if valuer, ok := reflect.TypeAssert[driver.Valuer](value); ok {
		return stringifyValuer(valuer)
	}

	switch value.Kind() {
	case reflect.String:
		return value.String()
	case reflect.Bool:
		return strconv.FormatBool(value.Bool())
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.FormatInt(value.Int(), 10)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return strconv.FormatUint(value.Uint(), 10)
	case reflect.Float32, reflect.Float64:
		return strconv.FormatFloat(value.Float(), 'g', -1, 64)
	case reflect.Slice:
		if value.Type().Elem().Kind() == reflect.Uint8 {
			return string(value.Bytes())
		}
	}

	encoded, err := json.Marshal(value.Interface())
	if err != nil {
		panic(fmt.Sprintf("tampering: unable to encode %s: %v", value.Type(), err))
	}

	return string(encoded)
}

func stringifyValuer(valuer driver.Valuer) string {
	raw, err := valuer.Value()
	if err != nil {
		panic(fmt.Sprintf("tampering: unable to encode %T: %v", valuer, err))
	}

	switch typed := raw.(type) {
	case nil:
		return "\x00"
	case []byte:
		return string(typed)
	case time.Time:
		return strconv.FormatInt(typed.UnixMicro(), 10)
	default:
		return fmt.Sprint(typed)
	}
}

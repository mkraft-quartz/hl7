package marshal

import (
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"time"

	"github.com/mkraft-quartz/hl7/hl7"
	"github.com/mkraft-quartz/hl7/internal/escape"
)

// Marshal errors.
var (
	// ErrNotStructValue indicates the value is not a struct.
	ErrNotStructValue = errors.New("value must be a struct or pointer to struct")
)

// Marshaler converts Go structs to HL7 messages.
type Marshaler interface {
	// Marshal creates a new HL7 message from the struct.
	// The struct fields should be tagged with hl7 tags specifying the location path.
	//
	// Example:
	//   type Patient struct {
	//       ID        string    `hl7:"PID.3"`
	//       LastName  string    `hl7:"PID.5.1"`
	//       FirstName string    `hl7:"PID.5.2"`
	//       DOB       time.Time `hl7:"PID.7,format=20060102"`
	//   }
	//
	//   patient := Patient{ID: "12345", LastName: "Smith"}
	//   msg, err := marshaler.Marshal(patient)
	Marshal(v interface{}) (hl7.Message, error)

	// MarshalInto populates an existing HL7 message with data from the struct.
	// This allows updating specific fields while preserving other message content.
	//
	// Example:
	//   msg, _ := parser.Parse(rawMessage)
	//   patient := Patient{ID: "12345", LastName: "Smith"}
	//   err := marshaler.MarshalInto(msg, patient)
	MarshalInto(msg hl7.Message, v interface{}) error
}

// marshaler is the concrete implementation of Marshaler.
type marshaler struct {
	config *marshalConfig
}

// NewMarshaler creates a new Marshaler with the given options.
func NewMarshaler(opts ...Option) Marshaler {
	cfg := defaultConfig()
	cfg.applyOptions(opts...)
	return &marshaler{config: cfg}
}

// Marshal creates a new HL7 message from the struct.
func (m *marshaler) Marshal(v interface{}) (hl7.Message, error) {
	rv, err := m.getStructValue(v)
	if err != nil {
		return nil, err
	}

	// Create a new message
	msg := hl7.NewEmptyMessage()

	// Marshal struct into message
	if err := m.marshalStruct(msg, rv); err != nil {
		return nil, err
	}

	return msg, nil
}

// MarshalInto populates an existing HL7 message with data from the struct.
func (m *marshaler) MarshalInto(msg hl7.Message, v interface{}) error {
	if msg == nil {
		return ErrNilMessage
	}

	rv, err := m.getStructValue(v)
	if err != nil {
		return err
	}

	return m.marshalStruct(msg, rv)
}

// getStructValue extracts the reflect.Value of a struct from an interface.
func (m *marshaler) getStructValue(v interface{}) (reflect.Value, error) {
	rv := reflect.ValueOf(v)

	// Handle pointers
	if rv.Kind() == reflect.Ptr {
		if rv.IsNil() {
			return reflect.Value{}, ErrNilPointer
		}
		rv = rv.Elem()
	}

	if rv.Kind() != reflect.Struct {
		return reflect.Value{}, ErrNotStructValue
	}

	return rv, nil
}

// marshalStruct marshals a struct value into an HL7 message.
func (m *marshaler) marshalStruct(msg hl7.Message, rv reflect.Value) error {
	rt := rv.Type()

	for i := 0; i < rv.NumField(); i++ {
		field := rv.Field(i)
		fieldType := rt.Field(i)

		// Skip unexported fields
		if !fieldType.IsExported() {
			continue
		}

		// Get and parse tag
		tag := fieldType.Tag.Get(m.config.tagName)
		if tag == "" {
			// Check if it's a nested struct without a tag
			if isNestedStruct(field.Type()) {
				if err := m.marshalStruct(msg, field); err != nil {
					return err
				}
			}
			continue
		}

		tagInfo, err := parseTag(tag)
		if err != nil {
			return fmt.Errorf("field %s: %w", fieldType.Name, err)
		}

		if tagInfo.ignore || !tagInfo.hasLocation() {
			continue
		}

		// Check if we should skip zero values
		if tagInfo.shouldOmit(m.config.omitEmpty) && isZeroValue(field) {
			continue
		}

		// Marshal field into message
		if err := m.marshalField(msg, field, tagInfo); err != nil {
			return fmt.Errorf("field %s: %w", fieldType.Name, err)
		}
	}

	return nil
}

// marshalField marshals a single field into the message.
func (m *marshaler) marshalField(msg hl7.Message, field reflect.Value, tagInfo *tagInfo) error {
	// Handle pointer types
	if field.Kind() == reflect.Ptr {
		if field.IsNil() {
			return nil // Skip nil pointers
		}
		field = field.Elem()
	}

	// Handle slice types: repetitions of a field, or segments
	if field.Kind() == reflect.Slice {
		return m.marshalSlice(msg, field, tagInfo)
	}

	// Handle nested structs (but not time.Time)
	if isNestedStruct(field.Type()) {
		return m.marshalNestedStruct(msg, field, tagInfo)
	}

	// Convert field value to string
	value, err := m.fieldToString(field, tagInfo)
	if err != nil {
		return err
	}

	if value == "" && tagInfo.shouldOmit(m.config.omitEmpty) {
		return nil
	}

	// Set value in message, creating segment if necessary
	return m.setMessageValue(msg, tagInfo, value)
}

// marshalSlice marshals a slice field into the message. Element i goes to
// repetition i of the field the tag names, or to segment i of that name when
// the elements are segments. Empty and nil elements are not written, but keep
// their place: the elements after them do not move up.
func (m *marshaler) marshalSlice(msg hl7.Message, field reflect.Value, tagInfo *tagInfo) error {
	if field.Len() == 0 {
		return nil
	}

	loc, bySegment, err := sliceLocation(tagInfo)
	if err != nil {
		return err
	}

	elemType := field.Type().Elem()
	if elemType.Kind() == reflect.Ptr {
		elemType = elemType.Elem()
	}
	if bySegment && !loc.HasField() && !isNestedStruct(elemType) {
		return fmt.Errorf("%w: %s names no field for the elements", hl7.ErrInvalidLocation, tagInfo.location)
	}

	for i := 0; i < field.Len(); i++ {
		elem := field.Index(i)

		// Handle pointer elements
		if elem.Kind() == reflect.Ptr {
			if elem.IsNil() {
				continue
			}
			elem = elem.Elem()
		}

		elemTag := *tagInfo
		elemTag.location = elementLocation(loc, bySegment, i)

		if isNestedStruct(elem.Type()) {
			if err := m.marshalNestedStruct(msg, elem, &elemTag); err != nil {
				return err
			}
			continue
		}

		value, err := m.fieldToString(elem, tagInfo)
		if err != nil {
			return err
		}

		if value == "" {
			continue
		}

		if err := m.setMessageValue(msg, &elemTag, value); err != nil {
			return err
		}
	}

	return nil
}

// sliceLocation parses the location of a slice field and reports whether its
// elements are segments. They are when the tag says so, and when the tag
// names a segment alone, since a segment has no repetitions but its own.
func sliceLocation(tagInfo *tagInfo) (loc *hl7.Location, bySegment bool, err error) {
	loc, err = hl7.ParseLocation(tagInfo.location)
	if err != nil {
		return nil, false, err
	}

	bySegment = tagInfo.segments || !loc.HasField()

	// The index a slice fills must be free for its elements
	if bySegment && loc.HasSegmentIndex() {
		return nil, false, fmt.Errorf("%w: %s has a segment index, and so has each element", hl7.ErrInvalidLocation, tagInfo.location)
	}
	if !bySegment && loc.HasRepetition() {
		return nil, false, fmt.Errorf("%w: %s has a repetition index, and so has each element", hl7.ErrInvalidLocation, tagInfo.location)
	}

	return loc, bySegment, nil
}

// elementLocation returns the location of element i of a slice at loc.
func elementLocation(loc *hl7.Location, bySegment bool, i int) string {
	elemLoc := loc.Clone()
	if bySegment {
		elemLoc.SegmentIndex = i
	} else {
		elemLoc.Repetition = i
	}
	return elemLoc.String()
}

// marshalNestedStruct handles nested struct fields.
func (m *marshaler) marshalNestedStruct(msg hl7.Message, field reflect.Value, tagInfo *tagInfo) error {
	rt := field.Type()

	for i := 0; i < field.NumField(); i++ {
		nestedField := field.Field(i)
		nestedFieldType := rt.Field(i)

		if !nestedFieldType.IsExported() {
			continue
		}

		tag := nestedFieldType.Tag.Get(m.config.tagName)
		if tag == "" {
			continue
		}

		nestedTagInfo, err := parseTag(tag)
		if err != nil {
			return fmt.Errorf("nested field %s: %w", nestedFieldType.Name, err)
		}

		if nestedTagInfo.ignore || !nestedTagInfo.hasLocation() {
			continue
		}

		// Combine parent location with nested location
		location := nestedTagInfo.location
		if tagInfo.location != "" && !startsWithSegment(location) {
			location = tagInfo.location + "." + location
			nestedTagInfo.location = location
		}

		if nestedTagInfo.shouldOmit(m.config.omitEmpty) && isZeroValue(nestedField) {
			continue
		}

		if err := m.marshalField(msg, nestedField, nestedTagInfo); err != nil {
			return fmt.Errorf("nested field %s: %w", nestedFieldType.Name, err)
		}
	}

	return nil
}

// setMessageValue sets a value in the message, creating the segment if
// necessary. The value is escaped, so that a delimiter or a line break in it
// stays part of the value instead of starting a new field or segment; a field
// tagged raw holds HL7 text already and is written as it is.
func (m *marshaler) setMessageValue(msg hl7.Message, tagInfo *tagInfo, value string) error {
	loc, err := hl7.ParseLocation(tagInfo.location)
	if err != nil {
		return err
	}

	if err := ensureSegment(msg, loc); err != nil {
		return err
	}

	if !tagInfo.raw && !isDelimiterField(loc) {
		value = escape.New(msg.Delimiters()).Escape(value)
	}

	return msg.SetAt(loc, value)
}

// ensureSegment adds segments to the message until the one loc names is
// there. An MSH segment starts with its two delimiter fields and goes first;
// a further segment of a name the message already has goes after the last of
// them, so that repeated segments stay together; any other goes to the end.
func ensureSegment(msg hl7.Message, loc *hl7.Location) error {
	want := 1
	if loc.HasSegmentIndex() {
		want = loc.SegmentIndex + 1
	}

	for have := len(msg.Segments(loc.Segment)); have < want; have++ {
		seg := hl7.NewSegment(loc.Segment)
		all := msg.AllSegments()
		at := len(all)

		if loc.Segment == mshSegment {
			delims := msg.Delimiters()
			if err := seg.SetField(1, hl7.NewField(1, delims.MSH1())); err != nil {
				return err
			}
			if err := seg.SetField(2, hl7.NewField(2, delims.RequiredEncodingCharacters())); err != nil {
				return err
			}
			if have == 0 {
				at = 0
			}
		}

		for i := len(all) - 1; i >= 0 && have > 0; i-- {
			if all[i].Name() == loc.Segment {
				at = i + 1
				break
			}
		}

		if err := msg.InsertSegment(at, seg); err != nil {
			return err
		}
	}

	return nil
}

// mshSegment is the name of the message header segment.
const mshSegment = "MSH"

// isDelimiterField reports whether loc is MSH-1 or MSH-2. They hold the
// delimiters themselves, so their values are never escaped or unescaped.
func isDelimiterField(loc *hl7.Location) bool {
	return loc.Segment == mshSegment && (loc.Field == 1 || loc.Field == 2)
}

// isNestedStruct reports whether t is a struct whose fields carry the
// locations, which is every struct but time.Time.
func isNestedStruct(t reflect.Type) bool {
	return t.Kind() == reflect.Struct && t != reflect.TypeOf(time.Time{})
}

// fieldToString converts a field value to its string representation.
func (m *marshaler) fieldToString(field reflect.Value, tagInfo *tagInfo) (string, error) {
	// Handle pointer
	if field.Kind() == reflect.Ptr {
		if field.IsNil() {
			return "", nil
		}
		field = field.Elem()
	}

	switch field.Kind() {
	case reflect.String:
		return field.String(), nil

	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.FormatInt(field.Int(), 10), nil

	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return strconv.FormatUint(field.Uint(), 10), nil

	case reflect.Float32:
		return strconv.FormatFloat(field.Float(), 'f', -1, 32), nil

	case reflect.Float64:
		return strconv.FormatFloat(field.Float(), 'f', -1, 64), nil

	case reflect.Bool:
		if field.Bool() {
			return "Y", nil
		}
		return "N", nil

	case reflect.Struct:
		// Check for time.Time
		if field.Type() == reflect.TypeOf(time.Time{}) {
			return m.timeToString(field.Interface().(time.Time), tagInfo), nil
		}
		return "", fmt.Errorf("%w: %s", ErrUnsupportedType, field.Type().String())

	default:
		return "", fmt.Errorf("%w: %s", ErrUnsupportedType, field.Type().String())
	}
}

// timeToString formats a time.Time value as a string.
func (m *marshaler) timeToString(t time.Time, tagInfo *tagInfo) string {
	if t.IsZero() {
		return ""
	}

	format := tagInfo.getTimeFormat(m.config.timeFormat)
	return t.In(m.config.timeLocation).Format(format)
}

// isZeroValue checks if a value is the zero value for its type.
func isZeroValue(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.Array, reflect.Map, reflect.Slice, reflect.String:
		return v.Len() == 0
	case reflect.Bool:
		return !v.Bool()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return v.Int() == 0
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return v.Uint() == 0
	case reflect.Float32, reflect.Float64:
		return v.Float() == 0
	case reflect.Interface, reflect.Ptr:
		return v.IsNil()
	case reflect.Struct:
		// Special case for time.Time
		if v.Type() == reflect.TypeOf(time.Time{}) {
			return v.Interface().(time.Time).IsZero()
		}
		// Check all fields
		for i := 0; i < v.NumField(); i++ {
			if !isZeroValue(v.Field(i)) {
				return false
			}
		}
		return true
	}
	return false
}

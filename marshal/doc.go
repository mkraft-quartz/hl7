// Package marshal provides struct marshaling and unmarshaling for HL7 v2.x messages.
//
// The marshal package enables bidirectional conversion between Go structs and
// HL7 messages using struct tags to specify field locations. This provides a
// type-safe, idiomatic Go way to work with HL7 message data.
//
// # Struct Tags
//
// Use the "hl7" struct tag to map struct fields to HL7 locations:
//
//	type Patient struct {
//	    ID        string    `hl7:"PID.3.1"`
//	    LastName  string    `hl7:"PID.5.1"`
//	    FirstName string    `hl7:"PID.5.2"`
//	    DOB       time.Time `hl7:"PID.7"`
//	    Gender    string    `hl7:"PID.8"`
//	    Address   string    `hl7:"PID.11"`
//	}
//
// # Unmarshaling (HL7 to Struct)
//
// Extract data from an HL7 message into a Go struct:
//
//	// Parse the HL7 message
//	p := parse.New()
//	msg, err := p.Parse(hl7Data)
//	if err != nil {
//	    log.Fatal(err)
//	}
//
//	// Unmarshal into struct
//	var patient Patient
//	if err := marshal.NewUnmarshaler().Unmarshal(msg, &patient); err != nil {
//	    log.Fatal(err)
//	}
//
//	fmt.Printf("Patient: %s %s (ID: %s)\n",
//	    patient.FirstName, patient.LastName, patient.ID)
//
// # Marshaling (Struct to HL7)
//
// Make an HL7 message from a Go struct, or write a struct into a message
// that exists:
//
//	patient := Patient{
//	    ID:        "12345",
//	    LastName:  "SMITH",
//	    FirstName: "JOHN",
//	    DOB:       time.Date(1980, 6, 15, 0, 0, 0, 0, time.UTC),
//	    Gender:    "M",
//	}
//
//	// A new message
//	msg, err := marshal.NewMarshaler().Marshal(&patient)
//	if err != nil {
//	    log.Fatal(err)
//	}
//
//	// Or into a message that was parsed or built before
//	if err := marshal.NewMarshaler().MarshalInto(msg, &patient); err != nil {
//	    log.Fatal(err)
//	}
//
// A segment the message does not have yet is added: MSH at the start, with
// its field separator (MSH-1) and encoding characters (MSH-2) filled from the
// message's delimiters, any other segment at the end. The segments therefore
// come in the order in which the struct's fields name them. MarshalInto
// changes the places the struct names and leaves the rest of the message as
// it is.
//
// # Escaping
//
// A value is data, not HL7 text. The marshaler escapes the message's
// delimiters in it (| becomes \F\, ^ becomes \S\, and so on), and line breaks
// and MLLP block characters as well (\X0D\, \X0A\, \X0B\, \X1C\), so that
// a name like "Smith|Jones" or a note with two lines stays one value and
// cannot start a new field or segment. The unmarshaler resolves the escape
// sequences again, so a value comes back as it went in.
//
// The raw option turns both off for a field whose value is HL7 text already,
// for example a whole name with its components:
//
//	type Patient struct {
//	    Family string `hl7:"PID.5.1"`   // "O^Neil" is written as O\S\Neil
//	    Name   string `hl7:"PID.5,raw"` // "Smith^John" stays two components
//	}
//
// MSH-1 and MSH-2 hold the delimiters themselves and are never escaped.
//
// # Supported Types
//
// The marshaler supports these Go types:
//   - string: Direct mapping to HL7 text values
//   - int, int8, int16, int32, int64: Numeric values
//   - uint, uint8, uint16, uint32, uint64: Unsigned numeric values
//   - float32, float64: Floating-point values
//   - bool: Boolean values (true/false, yes/no, Y/N)
//   - time.Time: Date and time values (configurable format)
//   - *T: Pointers to any supported type (nil = empty field)
//   - []T: Slices for repeating fields
//
// # Marshaler Options
//
// Configure marshaling behavior with functional options:
//
//	// Use a custom struct tag name
//	m := marshal.NewMarshaler(marshal.WithTagName("custom"))
//
//	// Omit zero-value fields when marshaling
//	m := marshal.NewMarshaler(marshal.WithOmitEmpty(true))
//
//	// Set time format (default: "20060102150405")
//	m := marshal.NewMarshaler(marshal.WithTimeFormat("20060102"))
//
//	// Set timezone for time parsing
//	loc, _ := time.LoadLocation("America/New_York")
//	m := marshal.NewMarshaler(marshal.WithTimeLocation(loc))
//
// # Time Formats
//
// Common HL7 time formats:
//   - "20060102" - Date only (YYYYMMDD)
//   - "20060102150405" - Date and time (YYYYMMDDHHMMSS)
//   - "20060102150405.000" - With milliseconds
//   - "20060102150405-0700" - With timezone offset
//
// Example with custom time format:
//
//	type Appointment struct {
//	    ScheduledTime time.Time `hl7:"SCH.11"`
//	}
//
//	u := marshal.NewUnmarshaler(
//	    marshal.WithTimeFormat("200601021504"),
//	)
//
//	var appt Appointment
//	err := u.Unmarshal(msg, &appt)
//
// # Repeating Fields and Segments
//
// A slice holds what repeats. Its elements are the repetitions of the field
// (separated by ~), or, with the segments option, one segment each:
//
//	type Patient struct {
//	    IDs       []string `hl7:"PID.3"`          // PID|||A~B~C
//	    Allergies []string `hl7:"AL1.3,segments"` // one AL1 segment per allergy
//	}
//
// A slice of structs gives each repetition, or each segment, its parts. A
// tag that names a segment alone means one segment per element:
//
//	type Contact struct {
//	    Number string `hl7:"1"` // component 1 of the repetition
//	    Email  string `hl7:"4"`
//	}
//
//	type Note struct {
//	    Source string `hl7:"2"` // field 2 of the segment
//	    Text   string `hl7:"3"`
//	}
//
//	type Patient struct {
//	    Contacts []Contact `hl7:"PID.13"` // PID-13: number^^^email~number^^^email
//	    Notes    []Note    `hl7:"NTE"`    // NTE segments
//	}
//
// Element i is repetition i or segment i. An empty or nil element is not
// written but keeps its place, so the elements after it do not move up.
// Segments the marshaler adds for a slice go after the last segment of that
// name. Reading a slice of plain values without the segments option collects
// the repetitions of every segment with the name.
//
// # Nested Structs
//
// Use nested structs for complex data types:
//
//	type Name struct {
//	    Family string `hl7:"1"`  // Component 1
//	    Given  string `hl7:"2"`  // Component 2
//	    Middle string `hl7:"3"`  // Component 3
//	    Suffix string `hl7:"4"`  // Component 4
//	    Prefix string `hl7:"5"`  // Component 5
//	}
//
//	type Patient struct {
//	    Name Name `hl7:"PID.5"`  // Maps to PID-5 (patient name)
//	}
//
// # Example: ADT Message Processing
//
//	// Define structs for ADT message
//	type ADTMessage struct {
//	    MessageType    string    `hl7:"MSH.9"`
//	    SendingApp     string    `hl7:"MSH.3"`
//	    MessageTime    time.Time `hl7:"MSH.7"`
//	    PatientID      string    `hl7:"PID.3.1"`
//	    PatientName    string    `hl7:"PID.5"`
//	    DOB            time.Time `hl7:"PID.7"`
//	    Gender         string    `hl7:"PID.8"`
//	    AttendingDoc   string    `hl7:"PV1.7"`
//	    AdmitTime      time.Time `hl7:"PV1.44"`
//	}
//
//	// Parse and unmarshal
//	msg, _ := parse.New().Parse(data)
//	var adt ADTMessage
//	if err := marshal.NewUnmarshaler().Unmarshal(msg, &adt); err != nil {
//	    log.Fatal(err)
//	}
//
//	// Process the structured data
//	fmt.Printf("ADT %s received for patient %s\n",
//	    adt.MessageType, adt.PatientName)
//
// # Error Handling
//
// An error names the struct field it belongs to and wraps its cause:
//
//	err := marshal.NewUnmarshaler().Unmarshal(msg, &patient)
//	if errors.Is(err, marshal.ErrUnsupportedType) {
//	    // a field of the struct has a type the package cannot fill
//	}
//
// An error for a value that does not parse as the field's type quotes that
// value, so it may hold patient data.
package marshal

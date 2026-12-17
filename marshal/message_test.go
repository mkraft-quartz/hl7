package marshal

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mkraft-quartz/hl7/encode"
	"github.com/mkraft-quartz/hl7/hl7"
	"github.com/mkraft-quartz/hl7/parse"
)

// These tests check what a marshaled message looks like on the wire, and
// that it reads back as the struct it was made from. All content is invented.

// wire encodes msg and returns its segments.
func wire(t *testing.T, msg hl7.Message) []string {
	t.Helper()
	data, err := encode.New().Encode(msg)
	if err != nil {
		t.Fatalf("Encode() error = %v", err)
	}
	return strings.Split(strings.TrimRight(string(data), "\r"), "\r")
}

// reparse encodes msg and parses the result, as a receiver would.
func reparse(t *testing.T, msg hl7.Message) hl7.Message {
	t.Helper()
	data, err := encode.New().Encode(msg)
	if err != nil {
		t.Fatalf("Encode() error = %v", err)
	}
	parsed, err := parse.New().Parse(data)
	if err != nil {
		t.Fatalf("Parse() of the marshaled message error = %v\n%q", err, data)
	}
	return parsed
}

func TestMarshaler_HeaderSegment(t *testing.T) {
	// The patient comes first in the struct; the header must still come
	// first in the message, with its delimiter fields.
	type Message struct {
		PatientID string `hl7:"PID.3.1"`
		Type      string `hl7:"MSH.9.1"`
		Trigger   string `hl7:"MSH.9.2"`
		ControlID string `hl7:"MSH.10"`
		Version   string `hl7:"MSH.12"`
	}

	in := Message{PatientID: "9000000001", Type: "SIU", Trigger: "S12", ControlID: "MSG0001", Version: "2.5.1"}

	msg, err := NewMarshaler().Marshal(in)
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}

	want := []string{
		`MSH|^~\&|||||||SIU^S12|MSG0001||2.5.1`,
		`PID|||9000000001`,
	}
	if got := wire(t, msg); !reflect.DeepEqual(got, want) {
		t.Errorf("message =\n%q\nwant\n%q", got, want)
	}

	parsed := reparse(t, msg)
	if got := parsed.Type(); got != "SIU^S12" {
		t.Errorf("Type() after parsing = %q, want %q", got, "SIU^S12")
	}
	if got := parsed.ControlID(); got != "MSG0001" {
		t.Errorf("ControlID() after parsing = %q, want %q", got, "MSG0001")
	}

	var out Message
	if err := NewUnmarshaler().Unmarshal(parsed, &out); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if out != in {
		t.Errorf("read back %+v, want %+v", out, in)
	}
}

func TestMarshaler_HeaderKeepsCustomDelimiters(t *testing.T) {
	type Message struct {
		Type string `hl7:"MSH.9.1"`
		Name string `hl7:"PID.5.1"`
	}

	delims := &hl7.Delimiters{Field: '#', Component: '*', Repetition: '~', Escape: '\\', SubComponent: '&', Truncation: '%'}
	msg := hl7.NewMessageWithDelimiters(delims)

	if err := NewMarshaler().MarshalInto(msg, Message{Type: "ADT", Name: "A#B|C"}); err != nil {
		t.Fatalf("MarshalInto() error = %v", err)
	}

	// The message's own field separator is escaped; | is an ordinary
	// character here.
	want := []string{`MSH#*~\&#######ADT`, `PID#####A\F\B|C`}
	if got := wire(t, msg); !reflect.DeepEqual(got, want) {
		t.Errorf("message =\n%q\nwant\n%q", got, want)
	}
}

func TestMarshaler_EscapesValues(t *testing.T) {
	type Patient struct {
		Family string `hl7:"PID.5.1"`
		Given  string `hl7:"PID.5.2"`
		Note   string `hl7:"NTE.3"`
	}

	tests := []struct {
		name   string
		family string
		wire   string // PID-5.1 as it must stand in the message
	}{
		{"field separator", "Smith|Jones", `Smith\F\Jones`},
		{"component separator", "Smith^Jones", `Smith\S\Jones`},
		{"subcomponent separator", "Smith&Jones", `Smith\T\Jones`},
		{"repetition separator", "Smith~Jones", `Smith\R\Jones`},
		{"escape character", `Smith\Jones`, `Smith\E\Jones`},
		{"what looks like an escape sequence", `Smith\F\Jones`, `Smith\E\F\E\Jones`},
		{"carriage return", "Smith\rMSH|^~\\&|EVIL", `Smith\X0D\MSH\F\\S\\R\\E\\T\\F\EVIL`},
		{"line feed", "Smith\nJones", `Smith\X0A\Jones`},
		{"end of an MLLP frame", "Smith\x1c\rJones", `Smith\X1C\\X0D\Jones`},
		{"start of an MLLP frame", "Smith\x0bJones", `Smith\X0B\Jones`},
		{"nothing to escape", "Müller-Lüdenscheidt O'Neil", "Müller-Lüdenscheidt O'Neil"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := Patient{Family: tt.family, Given: "Erika", Note: "line one\r\nline two | three"}

			msg, err := NewMarshaler().Marshal(in)
			if err != nil {
				t.Fatalf("Marshal() error = %v", err)
			}

			segments := wire(t, msg)
			wantPID := `PID|||||` + tt.wire + `^Erika`
			if len(segments) != 2 || segments[0] != wantPID {
				t.Fatalf("message = %q, want two segments, the first %q", segments, wantPID)
			}
			if want := `NTE|||line one\X0D\\X0A\line two \F\ three`; segments[1] != want {
				t.Errorf("note segment = %q, want %q", segments[1], want)
			}

			// A receiver gets the value back, and nothing next to it moved
			var out Patient
			if err := NewUnmarshaler().Unmarshal(msg, &out); err != nil {
				t.Fatalf("Unmarshal() error = %v", err)
			}
			if out != in {
				t.Errorf("read back %+v, want %+v", out, in)
			}
		})
	}
}

func TestMarshaler_RawFieldIsNotEscaped(t *testing.T) {
	type Patient struct {
		Name    string `hl7:"PID.5,raw"`
		Comment string `hl7:"NTE.3,raw"`
	}

	in := Patient{Name: "Mustermann^Erika", Comment: `one \T\ two`}

	msg, err := NewMarshaler().Marshal(in)
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}

	want := []string{`PID|||||Mustermann^Erika`, `NTE|||one \T\ two`}
	if got := wire(t, msg); !reflect.DeepEqual(got, want) {
		t.Errorf("message = %q, want %q", got, want)
	}

	parsed := reparse(t, msgWithHeader(t, msg))
	if got, _ := parsed.Get("PID.5.2"); got != "Erika" {
		t.Errorf("PID.5.2 = %q, want %q", got, "Erika")
	}

	var out Patient
	if err := NewUnmarshaler().Unmarshal(parsed, &out); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if out != in {
		t.Errorf("read back %+v, want %+v", out, in)
	}
}

// msgWithHeader gives msg the header a parser asks for.
func msgWithHeader(t *testing.T, msg hl7.Message) hl7.Message {
	t.Helper()
	type header struct {
		Type string `hl7:"MSH.9.1"`
	}
	if err := NewMarshaler().MarshalInto(msg, header{Type: "ADT"}); err != nil {
		t.Fatalf("MarshalInto() error = %v", err)
	}
	return msg
}

func TestUnmarshaler_UnescapesValues(t *testing.T) {
	type Patient struct {
		Family  string   `hl7:"PID.5.1"`
		RawName string   `hl7:"PID.5,raw"`
		Notes   []string `hl7:"NTE.3,segments"`
		Coding  string   `hl7:"MSH.2"`
	}

	data := strings.Join([]string{
		`MSH|^~\&|APP||||20260101120000||ADT^A01|1|P|2.5.1`,
		`PID|||1||M\T\M\S\Co^Erika`,
		`NTE|||first\.br\second`,
		`NTE|||50\F\50`,
	}, "\r")

	msg, err := parse.New().Parse([]byte(data))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}

	var got Patient
	if err := NewUnmarshaler().Unmarshal(msg, &got); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}

	want := Patient{
		Family:  "M&M^Co",
		RawName: `M\T\M\S\Co^Erika`,
		Notes:   []string{"first\nsecond", "50|50"},
		Coding:  `^~\&`,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Unmarshal() = %+v, want %+v", got, want)
	}
}

func TestMarshaler_SliceIsRepetitions(t *testing.T) {
	type Contact struct {
		Number string `hl7:"1"`
		Email  string `hl7:"4"`
	}
	type Patient struct {
		IDs      []string  `hl7:"PID.3"`
		Contacts []Contact `hl7:"PID.13"`
		Scores   []*int    `hl7:"PID.20.2"`
	}

	seven, nine := 7, 9
	in := Patient{
		IDs: []string{"A1", "B|2", "C3"},
		Contacts: []Contact{
			{Number: "+491700000001", Email: "erika@example.org"},
			{Number: "+492120000002"},
			{Email: "second@example.org"},
		},
		Scores: []*int{&seven, nil, &nine},
	}

	msg, err := NewMarshaler().Marshal(in)
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}

	// An empty string that is not tagged omitempty is written, so the
	// second contact has its (empty) fourth component.
	want := []string{
		`PID|||A1~B\F\2~C3||||||||||` +
			`+491700000001^^^erika@example.org~+492120000002^^^~^^^second@example.org` +
			`|||||||^7~~^9`,
	}
	if got := wire(t, msg); !reflect.DeepEqual(got, want) {
		t.Errorf("message =\n%q\nwant\n%q", got, want)
	}

	var out Patient
	if err := NewUnmarshaler().Unmarshal(reparse(t, msgWithHeader(t, msg)), &out); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if !reflect.DeepEqual(out, in) {
		t.Errorf("read back %+v, want %+v", out, in)
	}
}

func TestMarshaler_SliceIsSegments(t *testing.T) {
	type CustomField struct {
		ID    string `hl7:"1.1"`
		Label string `hl7:"1.2"`
		Kind  string `hl7:"2"`
		Value string `hl7:"3.2"`
	}
	type Appointment struct {
		ID     string        `hl7:"SCH.2.1"`
		Notes  []string      `hl7:"NTE.3,segments"`
		Name   string        `hl7:"PID.5.1"`
		Custom []CustomField `hl7:"ZCF"`
		Plans  []*string     `hl7:"IN1.1.2,segments"`
	}

	gkv := "GKV"
	in := Appointment{
		ID:    "5550000001",
		Notes: []string{"Bitte nüchtern erscheinen", "", "Zweite Notiz"},
		Name:  "Mustermann",
		Custom: []CustomField{
			{ID: "669a3", Label: "Aufenthaltsart", Kind: "Appointment", Value: "ambulant"},
			{ID: "669a4", Label: "Sprache", Kind: "Patient", Value: "de^en"},
		},
		Plans: []*string{&gkv},
	}

	msg, err := NewMarshaler().Marshal(in)
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}

	// One segment per element, in the order of the struct's fields; the
	// empty note keeps its segment, so the third note stays the third.
	want := []string{
		`SCH||5550000001`,
		`NTE|||Bitte nüchtern erscheinen`,
		`NTE`,
		`NTE|||Zweite Notiz`,
		`PID|||||Mustermann`,
		`ZCF|669a3^Aufenthaltsart|Appointment|^ambulant`,
		`ZCF|669a4^Sprache|Patient|^de\S\en`,
		`IN1|^GKV`,
	}
	if got := wire(t, msg); !reflect.DeepEqual(got, want) {
		t.Errorf("message =\n%q\nwant\n%q", got, want)
	}

	var out Appointment
	if err := NewUnmarshaler().Unmarshal(reparse(t, msgWithHeader(t, msg)), &out); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if !reflect.DeepEqual(out, in) {
		t.Errorf("read back %+v, want %+v", out, in)
	}
}

func TestMarshalInto_AddsToParsedMessage(t *testing.T) {
	data := strings.Join([]string{
		`MSH|^~\&|APP||||20260101120000||SIU^S12|1|P|2.5.1`,
		`SCH||1`,
		`NTE|||kept`,
		`PID|||1||Old^Erika~Alias^E`,
		`AIL|1`,
	}, "\r")

	msg, err := parse.New().Parse([]byte(data))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}

	type Update struct {
		Family string   `hl7:"PID.5.1"`
		Notes  []string `hl7:"NTE.3,segments"`
		IDs    []string `hl7:"PID.3"`
	}

	if err := NewMarshaler().MarshalInto(msg, Update{Family: "New", Notes: []string{"", "added"}, IDs: []string{"1", "2"}}); err != nil {
		t.Fatalf("MarshalInto() error = %v", err)
	}

	// Only what the struct names changes: the first note and the second
	// name stay, and the new note segment joins the one that was there.
	want := []string{
		`MSH|^~\&|APP||||20260101120000||SIU^S12|1|P|2.5.1`,
		`SCH||1`,
		`NTE|||kept`,
		`NTE|||added`,
		`PID|||1~2||New^Erika~Alias^E`,
		`AIL|1`,
	}
	if got := wire(t, msg); !reflect.DeepEqual(got, want) {
		t.Errorf("message =\n%q\nwant\n%q", got, want)
	}
}

func TestMarshaler_SliceLocationErrors(t *testing.T) {
	tests := []struct {
		name string
		v    interface{}
	}{
		{"repetition index on a slice of repetitions", struct {
			IDs []string `hl7:"PID.3[1]"`
		}{IDs: []string{"a"}}},
		{"segment index on a slice of segments", struct {
			Notes []string `hl7:"NTE[1].3,segments"`
		}{Notes: []string{"a"}}},
		{"segments of plain values without a field", struct {
			Notes []string `hl7:"NTE"`
		}{Notes: []string{"a"}}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := NewMarshaler().Marshal(tt.v); !errors.Is(err, hl7.ErrInvalidLocation) {
				t.Errorf("Marshal() error = %v, want %v", err, hl7.ErrInvalidLocation)
			}
		})
	}
}

func TestMarshaler_PointerToTime(t *testing.T) {
	type Patient struct {
		Born  *time.Time `hl7:"PID.7,format=20060102"`
		Death *time.Time `hl7:"PID.29,format=20060102"`
	}

	born := time.Date(1980, 2, 29, 0, 0, 0, 0, time.UTC)
	in := Patient{Born: &born}

	msg, err := NewMarshaler().Marshal(in)
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	if got, want := wire(t, msg), []string{`PID|||||||19800229`}; !reflect.DeepEqual(got, want) {
		t.Fatalf("message = %q, want %q", got, want)
	}

	var out Patient
	if err := NewUnmarshaler().Unmarshal(msg, &out); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if out.Born == nil || !out.Born.Equal(born) || out.Death != nil {
		t.Errorf("read back %+v, want Born %v and no Death", out, born)
	}
}

func TestUnmarshaler_PointerToNestedStruct(t *testing.T) {
	type Name struct {
		Family string `hl7:"1"`
		Given  string `hl7:"2"`
	}
	type Patient struct {
		Name  *Name `hl7:"PID.5"`
		Alias *Name `hl7:"PID.9"`
	}

	in := Patient{Name: &Name{Family: "Mustermann", Given: "Erika"}}

	msg, err := NewMarshaler().Marshal(in)
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}

	var out Patient
	if err := NewUnmarshaler().Unmarshal(msg, &out); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if !reflect.DeepEqual(out, in) {
		t.Errorf("read back %+v, want %+v", out, in)
	}
}

package xtreamcodes

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Timestamp converts between Unix timestamp strings/ints and time.Time.
type Timestamp struct {
	time.Time
	quoted bool
}

func (t Timestamp) MarshalJSON() ([]byte, error) {
	if t.quoted && t.Time.IsZero() {
		return []byte(`""`), nil // read from ""
	}
	if t.quoted {
		return []byte(`"` + strconv.FormatInt(t.Time.Unix(), 10) + `"`), nil
	}
	return []byte(strconv.FormatInt(t.Time.Unix(), 10)), nil
}

func (t *Timestamp) UnmarshalJSON(b []byte) error {
	t.quoted = strings.Contains(string(b), `"`)
	withoutQuotes := strings.ReplaceAll(string(b), `"`, "")
	if len(withoutQuotes) == 0 {
		return nil
	}
	ts, err := strconv.Atoi(withoutQuotes)
	if err != nil {
		return err
	}
	t.Time = time.Unix(int64(ts), 0)
	return nil
}

// ConvertibleBoolean allows JSON documents using 0/1 or "true"/"false" as booleans.
type ConvertibleBoolean struct {
	bool
	quoted bool
}

func (bit ConvertibleBoolean) MarshalJSON() ([]byte, error) {
	var bitSetVar int8
	if bit.bool {
		bitSetVar = 1
	}
	if bit.quoted {
		return json.Marshal(fmt.Sprint(bitSetVar))
	}
	return json.Marshal(bitSetVar)
}

func (bit *ConvertibleBoolean) UnmarshalJSON(data []byte) error {
	bit.quoted = strings.Contains(string(data), `"`)
	asString := strings.ReplaceAll(string(data), `"`, "")
	if asString == "1" || asString == "true" {
		bit.bool = true
	} else if asString == "0" || asString == "false" || asString == "" || asString == "null" {
		bit.bool = false
	} else {
		return fmt.Errorf("Boolean unmarshal error: invalid input %s", asString)
	}
	return nil
}

// FlexInt unmarshals from both quoted and unquoted JSON integers.
// Marshals as a quoted string ("123").
type FlexInt int64

func (fi FlexInt) MarshalJSON() ([]byte, error) {
	return []byte(strconv.Quote(strconv.FormatInt(int64(fi), 10))), nil
}

func (fi *FlexInt) UnmarshalJSON(data []byte) error {
	asStr := strings.Trim(string(data), `" `) // providers pad some quoted ints with spaces
	if asStr == "" || asStr == "null" {
		*fi = 0
		return nil
	}
	v, err := strconv.ParseInt(asStr, 10, 64)
	if err != nil {
		return err
	}
	*fi = FlexInt(v)
	return nil
}

// FlexNum unmarshals from both quoted and unquoted JSON integers.
// Marshals as a raw number (123).
type FlexNum int64

func (fn FlexNum) MarshalJSON() ([]byte, error) {
	return json.Marshal(int64(fn))
}

func (fn *FlexNum) UnmarshalJSON(data []byte) error {
	return (*FlexInt)(fn).UnmarshalJSON(data)
}

// FlexFloat unmarshals from both quoted strings and raw numbers.
// Marshals as a raw number (3.14).
type FlexFloat float64

func (ff FlexFloat) MarshalJSON() ([]byte, error) {
	return json.Marshal(float64(ff))
}

func (ff *FlexFloat) UnmarshalJSON(data []byte) error {
	if len(data) == 0 || string(data) == "null" {
		*ff = 0
		return nil
	}
	if data[0] == '"' {
		var s string
		if err := json.Unmarshal(data, &s); err != nil {
			return err
		}
		if s == "" {
			*ff = 0
			return nil
		}
		f, err := strconv.ParseFloat(s, 64)
		if err != nil {
			*ff = 0
			return nil
		}
		*ff = FlexFloat(f)
		return nil
	}
	var v float64
	if err := json.Unmarshal(data, &v); err != nil {
		*ff = 0
		return nil
	}
	*ff = FlexFloat(v)
	return nil
}

// PreservedInt unmarshals from quoted or unquoted JSON integers and marshals
// back in the form it was read. XC panels send tv_archive_duration as 0 when
// archiving is off but as "3" when it is on, and consumers re-serve it as sent.
type PreservedInt struct {
	Value  int64
	quoted bool
}

func (p PreservedInt) MarshalJSON() ([]byte, error) {
	s := strconv.FormatInt(p.Value, 10)
	if p.quoted {
		s = strconv.Quote(s)
	}
	return []byte(s), nil
}

func (p *PreservedInt) UnmarshalJSON(data []byte) error {
	var n FlexNum
	if err := n.UnmarshalJSON(data); err != nil {
		return err
	}
	p.Value, p.quoted = int64(n), len(data) > 0 && data[0] == '"'
	return nil
}

// PreservedString unmarshals from a JSON string or number and marshals back in
// the form it was read. Providers send stream ratings as 7.5, "7.5", "" or "n/A".
type PreservedString struct {
	Value  string
	number bool
}

func (p PreservedString) MarshalJSON() ([]byte, error) {
	if p.number {
		return []byte(p.Value), nil
	}
	return json.Marshal(p.Value)
}

func (p *PreservedString) UnmarshalJSON(data []byte) error {
	if len(data) > 0 && data[0] == '"' {
		p.number = false
		return json.Unmarshal(data, &p.Value)
	}
	var n json.Number
	err := json.Unmarshal(data, &n)
	p.Value, p.number = n.String(), n != ""
	return err
}

// JSONStringSlice handles fields that can be a single string or a string array.
type JSONStringSlice struct {
	Slice        []string `json:"-"`
	SingleString bool     `json:"-"`
}

func (b JSONStringSlice) MarshalJSON() ([]byte, error) {
	if !b.SingleString {
		return json.Marshal(b.Slice)
	}
	return json.Marshal(b.Slice[0])
}

func (b *JSONStringSlice) UnmarshalJSON(data []byte) error {
	if len(data) == 0 || string(data) == "null" {
		return nil
	}
	if data[0] == '"' {
		data = append([]byte(`[`), data...)
		data = append(data, []byte(`]`)...)
		b.SingleString = true
	}
	return json.Unmarshal(data, &b.Slice)
}

// Base64Value is base64 bytes that unmarshal from padded or unpadded, standard
// or URL-safe base64. Panels differ, and EPG titles arrive in all of these forms.
// Marshals as padded standard base64, like a plain []byte.
type Base64Value []byte

func (b Base64Value) MarshalJSON() ([]byte, error) {
	return json.Marshal([]byte(b))
}

func (b *Base64Value) UnmarshalJSON(data []byte) error {
	if string(data) == "null" {
		*b = nil
		return nil
	}
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	s = strings.TrimRight(strings.NewReplacer("\r", "", "\n", "", "-", "+", "_", "/").Replace(s), "=")
	out, err := base64.RawStdEncoding.DecodeString(s)
	*b = out
	return err
}

package aipolicy

import (
	"bytes"
	"encoding/json"
	"slices"
)

type Member struct {
	Key   string
	Value json.RawMessage
}

type Object struct {
	Members []Member
}

// ParseObject retains raw values and member order, rejecting duplicate
// keys throughout the document. File parsing errors have no policy code.
func ParseObject(b []byte) (*Object, error) {
	if !validJSON(b, false) {
		return nil, &Error{}
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if first, err := dec.Token(); err != nil || first != json.Delim('{') {
		return nil, &Error{}
	}
	o := &Object{}
	for dec.More() {
		key, err := dec.Token()
		var value json.RawMessage
		if err != nil || dec.Decode(&value) != nil {
			return nil, &Error{}
		}
		o.Members = append(o.Members, Member{Key: key.(string), Value: value})
	}
	return o, nil
}

func (o *Object) index(key string) int {
	return slices.IndexFunc(o.Members, func(m Member) bool { return m.Key == key })
}

func (o *Object) Get(key string) (json.RawMessage, bool) {
	i := o.index(key)
	if i < 0 {
		return nil, false
	}
	return o.Members[i].Value, true
}

// Set keeps an existing member in place and appends a new one.
func (o *Object) Set(key string, value json.RawMessage) {
	var compact bytes.Buffer
	if json.Compact(&compact, value) != nil {
		// Leave invalid values detectable by Bytes.
		value = nil
	} else {
		value = compact.Bytes()
	}
	if i := o.index(key); i >= 0 {
		o.Members[i].Value = value
		return
	}
	o.Members = append(o.Members, Member{Key: key, Value: value})
}

func (o *Object) Delete(key string) bool {
	i := o.index(key)
	if i < 0 {
		return false
	}
	o.Members = slices.Delete(o.Members, i, i+1)
	return true
}

func (o *Object) Bytes() ([]byte, error) {
	var raw, pretty bytes.Buffer
	raw.WriteByte('{')
	for i, member := range o.Members {
		if i != 0 {
			raw.WriteByte(',')
		}
		raw.Write(marshalKey(member.Key))
		raw.WriteByte(':')
		raw.Write(member.Value)
	}
	raw.WriteByte('}')
	if json.Indent(&pretty, raw.Bytes(), "", "  ") != nil {
		return nil, &Error{}
	}
	pretty.WriteByte('\n')
	return pretty.Bytes(), nil
}

// marshalKey encodes a member name without HTML escaping, so a user key such
// as "a<b" is written back as it was read.
func marshalKey(key string) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(key)
	return bytes.TrimSuffix(b.Bytes(), []byte("\n"))
}

package main

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
)

func writeFrame(w io.Writer, msg any) error {
	b, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	_, err = w.Write(append(b, 0))
	return err
}

func readFrame(r *bufio.Reader, msg any) error {
	b, err := r.ReadBytes(0)
	if err != nil {
		return err
	}
	return json.Unmarshal(b[:len(b)-1], msg)
}

type message struct {
	ID                    int
	SessionID, Method     string
	Params, Result, Error json.RawMessage
}

type browser struct {
	to         *os.File
	messages   chan message
	session    string
	frame      string
	id, screen int
	status     int
	loaded     bool
}

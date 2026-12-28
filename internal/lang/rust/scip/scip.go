// Package scip reads the few fields of a SCIP index that affected needs. The
// protobuf wire format is decoded by hand; the field numbers are those of
// scip.proto (github.com/scip-code/scip).
package scip

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
)

// The roles of an occurrence.
const Definition = 1

// Position encodings: what the column of an occurrence counts.
const (
	UTF8  = 1 // bytes
	UTF16 = 2
	UTF32 = 3 // characters
)

// Index is the documents of a SCIP index, by path relative to its root.
type Index map[string]*Document

type Document struct {
	Encoding    int
	Occurrences []Occurrence
	// Implements maps a symbol defined here to those it is an implementation of.
	Implements map[string][]string
}

// Occurrence is one use of a symbol, at the line and column where it starts,
// both counted from 0.
type Occurrence struct {
	Line, Col int
	Symbol    string
	Roles     int
}

var errTruncated = errors.New("scip: truncated or malformed index")

// Read loads an index file.
func Read(file string) (Index, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	idx, err := Decode(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return idx, nil
}

// fields calls f for each field of a message: with v for a varint, with b for
// a length-delimited one. The fixed-size wire types are skipped.
func fields(msg []byte, f func(num int, v uint64, b []byte) error) error {
	for len(msg) > 0 {
		tag, n := binary.Uvarint(msg)
		if n <= 0 {
			return errTruncated
		}
		msg = msg[n:]
		var v uint64
		var b []byte
		switch tag & 7 {
		case 0:
			if v, n = binary.Uvarint(msg); n <= 0 {
				return errTruncated
			}
		case 1:
			n = 8
		case 2:
			size, m := binary.Uvarint(msg)
			if m <= 0 || size > uint64(len(msg)-m) {
				return errTruncated
			}
			b, n = msg[m:m+int(size)], m+int(size)
		case 5:
			n = 4
		default:
			return errTruncated
		}
		if n > len(msg) {
			return errTruncated
		}
		msg = msg[n:]
		if err := f(int(tag>>3), v, b); err != nil {
			return err
		}
	}
	return nil
}

// Decode reads an Index message.
func Decode(data []byte) (Index, error) {
	idx := Index{}
	names := map[string]string{} // a symbol is repeated at every occurrence
	intern := func(b []byte) string {
		s, ok := names[string(b)]
		if !ok {
			s = string(b)
			names[s] = s
		}
		return s
	}
	err := fields(data, func(num int, _ uint64, b []byte) error {
		if num != 2 { // Index.documents
			return nil
		}
		doc := &Document{Implements: map[string][]string{}}
		rel := ""
		err := fields(b, func(num int, v uint64, b []byte) error {
			switch num {
			case 1: // relative_path
				rel = string(b)
			case 2: // occurrences
				o, err := occurrence(b, intern)
				if err != nil {
					return err
				}
				doc.Occurrences = append(doc.Occurrences, o)
			case 3: // symbols
				return information(b, intern, doc.Implements)
			case 6: // position_encoding
				doc.Encoding = int(v)
			}
			return nil
		})
		idx[rel] = doc
		return err
	})
	return idx, err
}

func occurrence(msg []byte, intern func([]byte) string) (Occurrence, error) {
	var o Occurrence
	err := fields(msg, func(num int, v uint64, b []byte) error {
		switch num {
		case 1: // range, packed: start line, start character, then the end
			line, n := binary.Uvarint(b)
			if n <= 0 {
				return errTruncated
			}
			col, m := binary.Uvarint(b[n:])
			if m <= 0 {
				return errTruncated
			}
			o.Line, o.Col = int(line), int(col)
		case 2: // symbol
			o.Symbol = intern(b)
		case 3: // symbol_roles
			o.Roles = int(v)
		case 8, 9: // single_line_range, multi_line_range: the newer form
			return fields(b, func(num int, v uint64, _ []byte) error {
				switch num {
				case 1:
					o.Line = int(v)
				case 2:
					o.Col = int(v)
				}
				return nil
			})
		}
		return nil
	})
	return o, err
}

// information reads the implementation relationships of a SymbolInformation.
func information(msg []byte, intern func([]byte) string, out map[string][]string) error {
	symbol := ""
	var implements []string
	err := fields(msg, func(num int, _ uint64, b []byte) error {
		switch num {
		case 1: // symbol
			symbol = intern(b)
		case 4: // relationships
			other, is := "", false
			err := fields(b, func(num int, v uint64, b []byte) error {
				switch num {
				case 1: // symbol
					other = intern(b)
				case 3: // is_implementation
					is = v != 0
				}
				return nil
			})
			if is {
				implements = append(implements, other)
			}
			return err
		}
		return nil
	})
	if symbol != "" && implements != nil {
		out[symbol] = implements
	}
	return err
}

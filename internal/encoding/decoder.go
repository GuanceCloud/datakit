// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

// Package encoding wrap internal charset encoding/decoding functions
package encoding

import (
	"errors"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"
)

var (
	supportedEncodings = []string{"utf8", "utf-16le", "utf-16be", "gbk", "gb18030", "none"}

	errUnknownCharacterEncoding = errors.New("unknown character encoding")
)

type Decoder struct {
	decoder *encoding.Decoder
}

func NewDecoder(enc string) (*Decoder, error) {
	var decoder *encoding.Decoder

	switch enc {
	case "utf-8":
		decoder = unicode.UTF8.NewDecoder()
	case "utf-16le":
		decoder = unicode.UTF16(unicode.LittleEndian, unicode.IgnoreBOM).NewDecoder()
	case "utf-16be":
		decoder = unicode.UTF16(unicode.BigEndian, unicode.IgnoreBOM).NewDecoder()
	case "gbk":
		decoder = simplifiedchinese.GBK.NewDecoder()
	case "gb18030":
		decoder = simplifiedchinese.GB18030.NewDecoder()
	case "none", "":
		decoder = encoding.Nop.NewDecoder()
	default:
		return nil, errUnknownCharacterEncoding
	}

	return &Decoder{decoder: decoder}, nil
}

func (d *Decoder) String(s string) (string, error) {
	return d.decoder.String(s)
}

func (d *Decoder) Bytes(b []byte) ([]byte, error) {
	return d.decoder.Bytes(b)
}

// CompletePrefix returns the number of bytes that can be decoded without EOF.
// Plain text uses UTF-8 character boundaries while retaining its original bytes.
func (d *Decoder) CompletePrefix(src []byte) int {
	dec := unicode.UTF8.NewDecoder()
	if d != nil && d.decoder.Transformer != transform.Nop {
		dec = d.decoder
	}
	dec.Reset()
	var scratch [4096]byte
	consumed := 0
	for consumed < len(src) {
		_, n, err := dec.Transform(scratch[:], src[consumed:], false)
		consumed += n
		if err != transform.ErrShortDst {
			break
		}
	}
	return consumed
}

func DetectEncoding(s string) (string, error) {
	for _, enc := range supportedEncodings {
		d, _ := NewDecoder(enc)
		if _, err := d.String(s); err != nil {
			continue
		}
		return enc, nil
	}

	return "", errUnknownCharacterEncoding
}

func DetectEncodingForBytes(b []byte) (string, error) {
	for _, enc := range supportedEncodings {
		d, _ := NewDecoder(enc)
		if _, err := d.Bytes(b); err != nil {
			continue
		}
		return enc, nil
	}

	return "", errUnknownCharacterEncoding
}

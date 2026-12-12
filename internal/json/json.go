// Package json centralizes the repository's encoding/json/v2 policy
package json

import (
	"bytes"
	jsonv1 "encoding/json"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"io"

	"github.com/Jeffail/gabs/v2"
)

// Decoder applies a reusable set of JSON decoding options.
type Decoder struct {
	options json.Options
}

var (
	preserveNumbers = json.WithUnmarshalers(json.UnmarshalFromFunc(
		func(decoder *jsontext.Decoder, value *any) error {
			if decoder.PeekKind() == '0' {
				*value = jsonv1.Number("")
			}
			return errors.ErrUnsupported
		},
	))

	// Default preserves arbitrary JSON numbers without losing integer precision.
	Default = Decoder{options: preserveNumbers}

	// Strict also rejects object members unknown to the target Go type.
	Strict = Decoder{options: json.JoinOptions(
		preserveNumbers,
		json.RejectUnknownMembers(true),
	)}
)

// Decode reads exactly one JSON document into a value of T.
func (decoder Decoder) Decode[T any](reader io.Reader) (T, error) {
	var value T
	if err := decoder.DecodeInto(reader, &value); err != nil {
		var zero T
		return zero, err
	}
	return value, nil
}

// DecodeInto reads exactly one JSON document into value.
func (decoder Decoder) DecodeInto(reader io.Reader, value any) error {
	return json.UnmarshalRead(reader, value, decoder.options)
}

// Unmarshal decodes one complete in-memory document without a streaming buffer
func (decoder Decoder) Unmarshal[T any](data []byte) (T, error) {
	var value T
	if err := decoder.UnmarshalInto(data, &value); err != nil {
		var zero T
		return zero, err
	}
	return value, nil
}

// UnmarshalInto decodes a document into a caller-supplied destination
func (decoder Decoder) UnmarshalInto(data []byte, value any) error {
	return json.Unmarshal(data, value, decoder.options)
}

// DecodeFrom reads the next value from an existing JSON token stream.
func (decoder Decoder) DecodeFrom(stream *jsontext.Decoder, value any) error {
	return json.UnmarshalDecode(stream, value, decoder.options)
}

// MarshalDocument formats a complete file with stable keys and a final newline
func MarshalDocument(value any) ([]byte, error) {
	var data bytes.Buffer
	encoder := jsontext.NewEncoder(&data, jsontext.WithIndent("  "))
	if err := json.MarshalEncode(encoder, value, json.Deterministic(true)); err != nil {
		return nil, err
	}
	return data.Bytes(), nil
}

// MergeObject recursively patches destination, replacing arrays and scalars
func MergeObject(destination, patch map[string]any) error {
	return gabs.Wrap(destination).MergeFn(gabs.Wrap(patch), func(_, source any) any {
		return source
	})
}

// Normalize converts typed values to independent JSON data while preserving
// exact numbers, including those nested inside maps and arrays
func Normalize[T any](value any) (T, error) {
	data, err := json.Marshal(value)
	if err != nil {
		var zero T
		return zero, err
	}
	return Default.Unmarshal[T](data)
}

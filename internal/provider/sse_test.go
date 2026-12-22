package provider

import (
	"bufio"
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestScanSSE(t *testing.T) {
	input := "event: a\ndata: {\"x\":1}\n\ndata: line1\ndata: line2\n\n: keepalive\n\nevent: b\r\ndata: two\r\n\r\n"
	var events []string
	var payloads []string
	err := scanSSE(bytes.NewReader([]byte(input)), func(event string, data []byte) error {
		events = append(events, event)
		payloads = append(payloads, string(data))
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"a", "", "b"}, events)
	assert.Equal(t, []string{"{\"x\":1}", "line1\nline2", "two"}, payloads)
}

func TestScanSSEEOFWithoutBlankLine(t *testing.T) {
	input := "data: final"
	var got []string
	err := scanSSE(bufio.NewReader(bytes.NewReader([]byte(input))), func(event string, data []byte) error {
		got = append(got, string(data))
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"final"}, got)
}

func TestScanSSEPropagatesHandlerError(t *testing.T) {
	input := "data: one\n\ndata: two\n\n"
	err := scanSSE(bytes.NewReader([]byte(input)), func(event string, data []byte) error {
		if string(data) == "two" {
			return assert.AnError
		}
		return nil
	})
	assert.ErrorIs(t, err, assert.AnError)
}

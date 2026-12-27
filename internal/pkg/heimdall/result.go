package heimdall

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

var (
	errResultShape = errors.New(`result file is not {"columns": [...], "data": [[...], ...]}`)
	emptyArray     = json.RawMessage(`[]`)
)

type resultset struct {
	Data       any    `json:"data,omitempty"`
	HasMore    bool   `json:"has_more,omitempty"`
	NextCursor string `json:"next_cursor,omitempty"`
}

// resultPreview is the first rows of a job's result. Columns and rows are kept as raw JSON, so
// values pass through exactly as stored: decoding them would turn large integers into float64.
type resultPreview struct {
	Columns   json.RawMessage   `json:"columns"`
	Data      []json.RawMessage `json:"data"`
	Truncated bool              `json:"truncated"`
}

// readResultPreview reads the first limit rows of a result file ({"columns": [...], "data":
// [...]}, keys in any order) and whether more rows follow. It holds at most limit rows in memory:
// once it has them and the columns, it stops reading; rows after the limit are skipped token by
// token when data comes before columns.
func readResultPreview(r io.Reader, limit int) (*resultPreview, error) {

	dec := json.NewDecoder(r)
	if err := expectDelim(dec, '{'); err != nil {
		return nil, err
	}

	p := &resultPreview{Columns: emptyArray, Data: []json.RawMessage{}}
	seenColumns := false

	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return nil, fmt.Errorf("result file: %w", err)
		}
		switch key {
		case `columns`:
			if err := decodeArray(dec, &p.Columns); err != nil {
				return nil, err
			}
			seenColumns = true
		case `data`:
			done, err := readRows(dec, p, limit, seenColumns)
			if err != nil {
				return nil, err
			}
			if done {
				return p, nil
			}
		default:
			if err := skipValue(dec); err != nil {
				return nil, err
			}
		}
	}

	if err := expectDelim(dec, '}'); err != nil {
		return nil, err
	}

	return p, nil

}

// readRows reads the data array's first limit rows into p. It reports done when the columns are
// already known and nothing more needs reading; otherwise it skips the rest of the array.
func readRows(dec *json.Decoder, p *resultPreview, limit int, seenColumns bool) (done bool, err error) {

	if err := expectDelim(dec, '['); err != nil {
		return false, err
	}

	for len(p.Data) < limit && dec.More() {
		var row json.RawMessage
		if err := decodeArray(dec, &row); err != nil {
			return false, err
		}
		p.Data = append(p.Data, row)
	}

	p.Truncated = dec.More()
	if p.Truncated && seenColumns {
		return true, nil
	}

	for dec.More() {
		if err := skipValue(dec); err != nil {
			return false, err
		}
	}

	return false, expectDelim(dec, ']')

}

// decodeArray decodes the next value into v and checks that it is a JSON array.
func decodeArray(dec *json.Decoder, v *json.RawMessage) error {
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("result file: %w", err)
	}
	if !bytes.HasPrefix(*v, []byte(`[`)) {
		return errResultShape
	}
	return nil
}

// expectDelim reads the next token and checks that it is the delimiter want.
func expectDelim(dec *json.Decoder, want json.Delim) error {
	tok, err := dec.Token()
	if err != nil {
		return fmt.Errorf("result file: %w", err)
	}
	if tok != want {
		return errResultShape
	}
	return nil
}

// skipValue reads past the next value without keeping it.
func skipValue(dec *json.Decoder) error {
	depth := 0
	for {
		tok, err := dec.Token()
		if err != nil {
			return fmt.Errorf("result file: %w", err)
		}
		switch tok {
		case json.Delim('{'), json.Delim('['):
			depth++
		case json.Delim('}'), json.Delim(']'):
			depth--
		}
		if depth == 0 {
			return nil
		}
	}
}

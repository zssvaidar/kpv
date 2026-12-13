package sample

import (
	"encoding/base64"
	"testing"
	"time"
)

func TestMapRecordKeepsTextAsText(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 13, 1, 2, 3, 400_000_000, time.UTC)
	got := MapRecord(Record{
		Key: []byte("orders"), Value: []byte("héllo"),
		Headers:   []Header{{Name: "h1", Value: []byte("v1")}},
		Timestamp: at, Partition: 2, Offset: 41,
	}, 1<<20)
	if got.Key == nil || *got.Key != "orders" || got.KeyEncoding != "" {
		t.Errorf("key = %v/%q, want text orders", got.Key, got.KeyEncoding)
	}
	if got.Value != "héllo" || got.ValueEncoding != "" {
		t.Errorf("value = %q/%q, want plain text", got.Value, got.ValueEncoding)
	}
	if got.Timestamp != "2026-12-13T01:02:03.400Z" {
		t.Errorf("timestamp = %q", got.Timestamp)
	}
	if got.Partition != 2 || got.Offset != 41 || got.Truncated || got.ValueBytes != 6 {
		t.Errorf("partition/offset/truncated/valueBytes = %d/%d/%v/%d, want 2/41/false/6", got.Partition, got.Offset, got.Truncated, got.ValueBytes)
	}
	if len(got.Headers) != 1 || got.Headers[0].Name != "h1" || got.Headers[0].Value == nil || *got.Headers[0].Value != "v1" {
		t.Errorf("headers = %+v", got.Headers)
	}
}

func TestMapRecordKeepsNullAndEmptyApart(t *testing.T) {
	t.Parallel()
	nullKey := MapRecord(Record{Key: nil, Value: []byte("x")}, 1<<20)
	if nullKey.Key != nil || nullKey.KeyEncoding != "" {
		t.Errorf("null key = %v/%q, want nil with no marker", nullKey.Key, nullKey.KeyEncoding)
	}
	emptyKey := MapRecord(Record{Key: []byte{}, Value: []byte{}}, 1<<20)
	if emptyKey.Key == nil || *emptyKey.Key != "" || emptyKey.KeyEncoding != "" {
		t.Errorf("empty key = %v/%q, want a pointer to the empty string", emptyKey.Key, emptyKey.KeyEncoding)
	}
	if emptyKey.Value != "" || emptyKey.ValueBytes != 0 || emptyKey.Truncated {
		t.Errorf("empty payload = %q/%d/%v, want empty text with valueBytes 0", emptyKey.Value, emptyKey.ValueBytes, emptyKey.Truncated)
	}
	withHeaders := MapRecord(Record{Value: []byte("x"), Headers: []Header{
		{Name: "absent", Value: nil},
		{Name: "empty", Value: []byte{}},
	}}, 1<<20)
	if withHeaders.Headers[0].Value != nil {
		t.Errorf("a header with no value mapped to %q, want null", *withHeaders.Headers[0].Value)
	}
	if withHeaders.Headers[1].Value == nil || *withHeaders.Headers[1].Value != "" {
		t.Errorf("an empty header value mapped to %v, want a pointer to the empty string", withHeaders.Headers[1].Value)
	}
}

func TestMapRecordBase64RoundTripsNonTextBytes(t *testing.T) {
	t.Parallel()
	for name, data := range map[string][]byte{
		"non-utf8":    {0xff, 0xfe},
		"nul-bearing": {'a', 0, 'b'},
		"lone-nul":    {0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := MapRecord(Record{Key: data, Value: data, Headers: []Header{{Name: "h", Value: data}}}, 1<<20)
			check := func(field, text, encoding string, want []byte) {
				t.Helper()
				if encoding != "base64" {
					t.Errorf("%s encoding = %q, want base64", field, encoding)
				}
				decoded, err := base64.StdEncoding.DecodeString(text)
				if err != nil || string(decoded) != string(want) {
					t.Errorf("%s round trip = %v, %v; want the exact bytes %v", field, decoded, err, want)
				}
			}
			if got.Key == nil {
				t.Fatal("key is nil")
			}
			check("key", *got.Key, got.KeyEncoding, data)
			check("value", got.Value, got.ValueEncoding, data)
			if got.Headers[0].Value == nil {
				t.Fatal("header value is nil")
			}
			check("header", *got.Headers[0].Value, got.Headers[0].ValueEncoding, data)
			if got.ValueBytes != len(data) || got.Truncated {
				t.Errorf("valueBytes/truncated = %d/%v, want %d/false", got.ValueBytes, got.Truncated, len(data))
			}
		})
	}
}

func TestMapRecordTruncatesThePayloadOnly(t *testing.T) {
	t.Parallel()
	got := MapRecord(Record{
		Key: []byte("12345678"), Value: []byte("12345678"),
		Headers: []Header{{Name: "h", Value: []byte("12345678")}},
	}, 4)
	if got.Value != "1234" || !got.Truncated || got.ValueBytes != 8 {
		t.Errorf("value = %q truncated=%v valueBytes=%d, want 1234/true/8", got.Value, got.Truncated, got.ValueBytes)
	}
	// The cap is the payload's; a key or header over it is returned whole
	// rather than silently shortened (message.go, sample/CLAUDE.md).
	if got.Key == nil || *got.Key != "12345678" {
		t.Errorf("key = %v, want the whole key", got.Key)
	}
	if got.Headers[0].Value == nil || *got.Headers[0].Value != "12345678" {
		t.Errorf("header = %v, want the whole value", got.Headers[0].Value)
	}
}

func TestMapRecordTruncationAcrossACharacterBoundary(t *testing.T) {
	t.Parallel()
	original := []byte("ééé") // 6 bytes; a cap of 3 keeps one é and half of the next.
	got := MapRecord(Record{Value: original}, 3)
	if !got.Truncated || got.ValueBytes != 6 || got.ValueEncoding != "base64" {
		t.Errorf("truncated=%v valueBytes=%d encoding=%q, want true/6/base64", got.Truncated, got.ValueBytes, got.ValueEncoding)
	}
	decoded, err := base64.StdEncoding.DecodeString(got.Value)
	if err != nil || string(decoded) != string(original[:3]) {
		t.Errorf("kept bytes = %v (%v), want the payload's first 3 bytes", decoded, err)
	}
}

func TestMapRecordAtTheCapIsNotTruncated(t *testing.T) {
	t.Parallel()
	got := MapRecord(Record{Value: []byte("1234")}, 4)
	if got.Truncated || got.ValueBytes != 4 {
		t.Errorf("truncated=%v valueBytes=%d, want false/4", got.Truncated, got.ValueBytes)
	}
}

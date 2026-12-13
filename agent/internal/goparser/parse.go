package goparser

import (
	"context"
	"encoding/json"
	"fmt"
)

// inspect is the recognizer. It is a package variable only so a test can
// replace it with one that panics and watch the boundary below recover it;
// nothing else assigns it.
var inspect = recognize

// parse is the in-process parser parser.InProcess calls: it answers the
// contract document as JSON bytes for one file's source, exactly what a
// sidecar would write to stdout.
func parse(ctx context.Context, source []byte) ([]byte, error) {
	answer, failed := boundary(ctx, source)
	if failed != nil {
		return nil, failed
	}
	return json.Marshal(answer)
}

// boundary recovers a panic in the recognizer, so no input can take the
// agent down: a panic is an unparseable answer naming the panic's value, as
// any other failure to read the file is. The only error that leaves here is
// the context's own.
func boundary(ctx context.Context, source []byte) (answer document, failed error) {
	defer func() {
		if value := recover(); value != nil {
			answer, failed = unparseableDocument(source, fmt.Sprintf(panicSentence, value)), nil
		}
	}()
	return inspect(ctx, source)
}

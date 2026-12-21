package catalog

// A pipeline's saved message sets (#28) are one file, kpv-messages.json, at
// the top of the pipeline directory beside pipeline.yaml. This file reads and
// writes it whole, as bytes, with the hash guard source writes have; what the
// bytes mean (the sets, their names, their counts and sizes) is decided by
// the caller. The file is never deleted here: no sets is a file holding none.

// MessagesFileName is the name of the saved message sets file at the top of a
// pipeline directory. The source API refuses it there (KindReserved), the
// listing marks it Reserved, and a working copy never stages it.
const MessagesFileName = "kpv-messages.json"

// MessagesFile is a pipeline's kpv-messages.json as read. Present is false
// when there is no file, and then Data is nil and SHA256 empty.
type MessagesFile struct {
	Location
	// Data is the file's bytes, exactly as read.
	Data []byte
	// SHA256 is the lowercase hex SHA-256 of Data.
	SHA256 string
	// Present reports whether the file is there.
	Present bool
}

// MessagesWrite is a whole new kpv-messages.json for the pipeline at
// Location, guarded by exactly one of ExpectedSHA256 (the hash a read
// answered) and ExpectedAbsent (no file is there).
type MessagesWrite struct {
	Location
	// Data is the bytes to write, exactly.
	Data []byte
	// ExpectedSHA256 is the hash of the file being replaced.
	ExpectedSHA256 string
	// ExpectedAbsent says no file is there yet.
	ExpectedAbsent bool
}

// ReadMessages reads the pipeline's kpv-messages.json at location.
//
// A location that is not a single directory name is KindInvalid and nothing
// is touched. The root answers as Open answers it (KindNotAuthorized,
// KindRootUnavailable), and a directory that is not a listed pipeline is
// KindNotFound. A missing file is no error: it answers Present false. The
// file is read by its single name in the pinned pipeline directory as
// ReadSource reads one: a link is KindLink, or KindChanged when it was
// swapped in while being opened; a directory, FIFO or device is
// KindNotRegularFile; a file over MaxFileSize KindTooLarge, not read past
// the limit; bytes that are not UTF-8 or hold a NUL KindNotText. The bytes
// are answered exactly as read.
func (c *Catalog) ReadMessages(location Location) (*MessagesFile, error) {
	if !validLocation(location) {
		return nil, &Error{Kind: KindInvalid}
	}
	dir, release, err := c.pinPipelineDirectory(location)
	if err != nil {
		return nil, err
	}
	defer release()
	data, err := c.readSourceIn(location.Root, dir, MessagesFileName)
	if err == errNoSource {
		return &MessagesFile{Location: location}, nil
	}
	if err == nil {
		err = c.rootStatusError(location.Root)
	}
	if err != nil {
		return nil, err
	}
	return &MessagesFile{Location: location, Data: data, SHA256: digest(data), Present: true}, nil
}

// WriteMessages replaces the pipeline's kpv-messages.json at write.Location
// with write.Data and answers the SHA-256 of the bytes written.
//
// Every refusal ReadMessages has applies, checked the same way. Neither or
// both of ExpectedSHA256 and ExpectedAbsent is KindInvalid; data over
// MaxFileSize is KindTooLarge and data that is not UTF-8 or holds a NUL
// KindNotText, before anything is touched. With ExpectedSHA256, a file that
// is not there is KindNotFound and one with another hash KindChanged with its
// current hash in Error.SHA256; with ExpectedAbsent, a file that is there is
// KindExists. Neither writes anything. The file is written with
// Path.WriteAtomically by its single name in the pinned pipeline directory
// (0644 when new; an existing file keeps its mode), so a write that fails
// part-way leaves the previous bytes in place (KindIO). Writes are serialized
// with WriteSource, a save and a working copy's apply (Catalog.source), so a
// second write with the same expected hash sees the first's and is
// KindChanged.
func (c *Catalog) WriteMessages(write MessagesWrite) (string, error) {
	switch {
	case !validLocation(write.Location) || write.ExpectedAbsent == (write.ExpectedSHA256 != ""):
		return "", &Error{Kind: KindInvalid}
	case len(write.Data) > MaxFileSize:
		return "", &Error{Kind: KindTooLarge}
	case !isText(write.Data):
		return "", &Error{Kind: KindNotText}
	}

	c.source.Lock()
	defer c.source.Unlock()

	dir, release, err := c.pinPipelineDirectory(write.Location)
	if err != nil {
		return "", err
	}
	defer release()

	current, err := c.readSourceIn(write.Root, dir, MessagesFileName)
	switch {
	case err == errNoSource && write.ExpectedAbsent:
	case err != nil:
		return "", err
	case write.ExpectedAbsent:
		return "", &Error{Kind: KindExists}
	case digest(current) != write.ExpectedSHA256:
		return "", &Error{Kind: KindChanged, SHA256: digest(current)}
	}
	if fault := c.rootStatusError(write.Root); fault != nil {
		return "", fault
	}

	file, err := dir.Join(MessagesFileName)
	if err != nil {
		return "", &Error{Kind: KindInvalid}
	}
	if err := c.replaceFile(write.Root, file, write.Data); err != nil {
		return "", err
	}
	return digest(write.Data), nil
}

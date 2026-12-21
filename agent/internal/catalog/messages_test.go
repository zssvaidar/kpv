// Saved message sets (#28): kpv-messages.json read and written as bytes with
// the hash guard, and refused everywhere a source file is read, written,
// listed or staged.

package catalog

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
)

const messagesText = `{"version":1,"sets":[]}`

func TestMessagesReadOfAPipelineWithoutTheFileIsAbsent(t *testing.T) {
	t.Parallel()
	w, root, orders := sourceWorld(t)
	before := sourcetest.Snapshot(t, root)
	got, err := w.catalog.ReadMessages(orders)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got.Present || got.Data != nil || got.SHA256 != "" || got.Location != orders {
		t.Errorf("an absent file read as %+v", got)
	}
	if after := sourcetest.Snapshot(t, root); !reflect.DeepEqual(before, after) {
		t.Errorf("a read changed the disk")
	}
}

func TestMessagesWriteWithExpectedAbsentCreatesTheFile(t *testing.T) {
	t.Parallel()
	w, root, orders := sourceWorld(t)
	before := sourcetest.Snapshot(t, root)
	hash, err := w.catalog.WriteMessages(MessagesWrite{Location: orders, Data: []byte(messagesText), ExpectedAbsent: true})
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	if hash != hashOf(messagesText) {
		t.Errorf("the write answered %s, want %s", hash, hashOf(messagesText))
	}
	got, err := w.catalog.ReadMessages(orders)
	if err != nil || !got.Present || string(got.Data) != messagesText || got.SHA256 != hash {
		t.Errorf("read back %+v %v", got, err)
	}
	path := filepath.Join(root, "orders", MessagesFileName)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o644 {
		t.Errorf("the file's mode is %v, want 0644", info.Mode().Perm())
	}
	after := sourcetest.Snapshot(t, root)
	delete(after, filepath.Join("orders", MessagesFileName))
	if !reflect.DeepEqual(before, after) {
		t.Errorf("the write changed more than the new file:\nbefore %v\nafter  %v", before, after)
	}
}

func TestMessagesWriteThatDoesNotMatchWhatIsOnDiskWritesNothing(t *testing.T) {
	t.Parallel()
	w, root, orders := sourceWorld(t)
	path := filepath.Join(root, "orders", MessagesFileName)

	// ExpectedSHA256 with no file is notFound and creates nothing.
	before := sourcetest.Snapshot(t, root)
	if _, err := w.catalog.WriteMessages(MessagesWrite{Location: orders, Data: []byte("x"), ExpectedSHA256: hashOf("y")}); sourceKind(t, err) != KindNotFound {
		t.Errorf("a hash with no file: %v", err)
	}
	if after := sourcetest.Snapshot(t, root); !reflect.DeepEqual(before, after) {
		t.Errorf("a refused write changed the disk")
	}

	// ExpectedAbsent over a file is exists, the bytes unchanged.
	write(t, path, messagesText)
	if _, err := w.catalog.WriteMessages(MessagesWrite{Location: orders, Data: []byte("x"), ExpectedAbsent: true}); sourceKind(t, err) != KindExists {
		t.Errorf("absent over a file: %v", err)
	}
	if got := read(t, path); got != messagesText {
		t.Errorf("a refused write left %q", got)
	}

	// A wrong hash is changed with the current hash, the bytes unchanged.
	_, err := w.catalog.WriteMessages(MessagesWrite{Location: orders, Data: []byte("x"), ExpectedSHA256: hashOf("other")})
	var fault *Error
	if !errors.As(err, &fault) || fault.Kind != KindChanged || fault.SHA256 != hashOf(messagesText) {
		t.Errorf("a wrong hash answered %v", err)
	}
	if got := read(t, path); got != messagesText {
		t.Errorf("a refused write left %q", got)
	}

	// The right hash replaces it; the old hash is then changed.
	next := `{"version":1,"sets":[{"name":"a"}]}`
	hash, err := w.catalog.WriteMessages(MessagesWrite{Location: orders, Data: []byte(next), ExpectedSHA256: hashOf(messagesText)})
	if err != nil || hash != hashOf(next) {
		t.Fatalf("the right hash: %s %v", hash, err)
	}
	if got := read(t, path); got != next {
		t.Errorf("the write left %q", got)
	}
	_, err = w.catalog.WriteMessages(MessagesWrite{Location: orders, Data: []byte("x"), ExpectedSHA256: hashOf(messagesText)})
	if !errors.As(err, &fault) || fault.Kind != KindChanged || fault.SHA256 != hashOf(next) {
		t.Errorf("a second write with the old hash answered %v", err)
	}
	if got := read(t, path); got != next {
		t.Errorf("the second write left %q", got)
	}
}

func TestMessagesRequestsThatAreNotValidOrNotAPipelineAreRefused(t *testing.T) {
	t.Parallel()
	w, root, orders := sourceWorld(t)
	mkdir(t, filepath.Join(root, "plain"))
	before := sourcetest.Snapshot(t, root)
	for name, test := range map[string]struct {
		write MessagesWrite
		want  ErrorKind
	}{
		"neither guard": {MessagesWrite{Location: orders, Data: []byte("x")}, KindInvalid},
		"both guards":   {MessagesWrite{Location: orders, Data: []byte("x"), ExpectedAbsent: true, ExpectedSHA256: hashOf("x")}, KindInvalid},
	} {
		if _, err := w.catalog.WriteMessages(test.write); sourceKind(t, err) != test.want {
			t.Errorf("%s: %v", name, err)
		}
	}
	elsewhere := Location{Root: filepath.Join(w.home, "outside"), Directory: "orders"}
	for name, test := range map[string]struct {
		location Location
		want     ErrorKind
	}{
		"an empty root":                 {Location{Directory: "orders"}, KindInvalid},
		"a directory with a slash":      {Location{Root: root, Directory: "a/b"}, KindInvalid},
		"a parent directory":            {Location{Root: root, Directory: ".."}, KindInvalid},
		"a directory with no pipeline":  {Location{Root: root, Directory: "plain"}, KindNotFound},
		"a missing pipeline":            {Location{Root: root, Directory: "gone"}, KindNotFound},
		"a root that is not a pipeline": {Location{Root: root}, KindNotFound},
		"an unauthorized root":          {elsewhere, KindNotAuthorized},
	} {
		if _, err := w.catalog.ReadMessages(test.location); sourceKind(t, err) != test.want {
			t.Errorf("read %s: %v", name, err)
		}
		if _, err := w.catalog.WriteMessages(MessagesWrite{Location: test.location, Data: []byte("x"), ExpectedAbsent: true}); sourceKind(t, err) != test.want {
			t.Errorf("write %s: %v", name, err)
		}
	}
	if after := sourcetest.Snapshot(t, root); !reflect.DeepEqual(before, after) {
		t.Errorf("a refused request changed the disk")
	}
}

func TestMessagesBytesOverTheCapOrNotTextAreRefusedBeforeTheDiskIsTouched(t *testing.T) {
	t.Parallel()
	w, root, orders := sourceWorld(t)
	path := filepath.Join(root, "orders", MessagesFileName)
	before := sourcetest.Snapshot(t, root)
	for name, test := range map[string]struct {
		data []byte
		want ErrorKind
	}{
		"one byte over": {[]byte(strings.Repeat("x", MaxFileSize+1)), KindTooLarge},
		"a NUL":         {[]byte("a\x00b"), KindNotText},
		"not UTF-8":     {[]byte{0xff, 0xfe}, KindNotText},
	} {
		if _, err := w.catalog.WriteMessages(MessagesWrite{Location: orders, Data: test.data, ExpectedAbsent: true}); sourceKind(t, err) != test.want {
			t.Errorf("%s: %v", name, err)
		}
	}
	if after := sourcetest.Snapshot(t, root); !reflect.DeepEqual(before, after) {
		t.Errorf("a refused write changed the disk")
	}
	exact := strings.Repeat("x", MaxFileSize)
	if _, err := w.catalog.WriteMessages(MessagesWrite{Location: orders, Data: []byte(exact), ExpectedAbsent: true}); err != nil {
		t.Errorf("exactly MaxFileSize: %v", err)
	}
	if got := read(t, path); got != exact {
		t.Errorf("exactly MaxFileSize wrote %d bytes", len(got))
	}
	write(t, path, exact+"x")
	if _, err := w.catalog.ReadMessages(orders); sourceKind(t, err) != KindTooLarge {
		t.Errorf("a file over MaxFileSize on disk: %v", err)
	}
}

func TestMessagesFileThatIsALinkOrADirectoryIsNeverFollowed(t *testing.T) {
	t.Parallel()
	w, root, orders := sourceWorld(t)
	target := filepath.Join(root, "orders", "src", "main.py")
	if err := os.Symlink(target, filepath.Join(root, "orders", MessagesFileName)); err != nil {
		t.Fatal(err)
	}
	before := sourcetest.Snapshot(t, root)
	if _, err := w.catalog.ReadMessages(orders); sourceKind(t, err) != KindLink {
		t.Errorf("read a link: %v", err)
	}
	for name, write := range map[string]MessagesWrite{
		"absent": {Location: orders, Data: []byte("x"), ExpectedAbsent: true},
		"hash":   {Location: orders, Data: []byte("x"), ExpectedSHA256: hashOf("print('hi')\n")},
	} {
		if _, err := w.catalog.WriteMessages(write); sourceKind(t, err) != KindLink {
			t.Errorf("write a link, %s: %v", name, err)
		}
	}
	if after := sourcetest.Snapshot(t, root); !reflect.DeepEqual(before, after) {
		t.Errorf("a write through a link changed the disk")
	}

	billing := Location{Root: root, Directory: "billing"}
	pipelineAt(t, root, "billing", "billing")
	mkdir(t, filepath.Join(root, "billing", MessagesFileName))
	if _, err := w.catalog.ReadMessages(billing); sourceKind(t, err) != KindNotRegularFile {
		t.Errorf("read a directory: %v", err)
	}
	if _, err := w.catalog.WriteMessages(MessagesWrite{Location: billing, Data: []byte("x"), ExpectedAbsent: true}); sourceKind(t, err) != KindNotRegularFile {
		t.Errorf("write a directory: %v", err)
	}
}

func TestMessagesWriteThatFailsPartwayLeavesThePreviousBytes(t *testing.T) {
	t.Parallel()
	w, root, orders := sourceWorld(t)
	write(t, filepath.Join(root, "orders", MessagesFileName), messagesText)
	w.catalog.hook.midSourceWrite = func() error { return errors.New("the disk is full") }
	before := sourcetest.Snapshot(t, root)
	_, err := w.catalog.WriteMessages(MessagesWrite{Location: orders, Data: []byte(`{"version":1,"sets":[{"name":"new"}]}`), ExpectedSHA256: hashOf(messagesText)})
	if sourceKind(t, err) != KindIO {
		t.Errorf("a failed write answered %v", err)
	}
	if fault := err.Error(); strings.Contains(fault, "disk") || strings.Contains(fault, root) {
		t.Errorf("the error carries the underlying failure or a path: %s", fault)
	}
	if after := sourcetest.Snapshot(t, root); !reflect.DeepEqual(before, after) {
		t.Errorf("a failed write changed the disk:\nbefore %v\nafter  %v", before, after)
	}
}

func TestMessagesFileIsReservedToTheSourceAPIOnlyAtTheTop(t *testing.T) {
	t.Parallel()
	w, root, orders := sourceWorld(t)
	write(t, filepath.Join(root, "orders", MessagesFileName), messagesText)
	before := sourcetest.Snapshot(t, root)
	for _, path := range []string{"kpv-messages.json", "KPV-Messages.JSON"} {
		if _, err := w.catalog.ReadSource(orders, path); sourceKind(t, err) != KindReserved {
			t.Errorf("read %s: %v", path, err)
		}
		if _, err := w.catalog.WriteSource(SourceWrite{Location: orders, Path: path, Text: "x", ExpectedSHA256: hashOf(messagesText)}); sourceKind(t, err) != KindReserved {
			t.Errorf("write %s: %v", path, err)
		}
	}
	if after := sourcetest.Snapshot(t, root); !reflect.DeepEqual(before, after) {
		t.Errorf("a refused source request changed the disk")
	}
	// Deeper than the top it is an ordinary source file.
	nested := "sub/" + MessagesFileName
	if _, err := w.catalog.WriteSource(SourceWrite{Location: orders, Path: nested, Text: "nested\n", ExpectedAbsent: true}); err != nil {
		t.Fatalf("write %s: %v", nested, err)
	}
	if got, err := w.catalog.ReadSource(orders, nested); err != nil || string(got.Text) != "nested\n" {
		t.Errorf("read %s: %+v %v", nested, got, err)
	}
}

func TestMessagesFileIsNeverStaged(t *testing.T) {
	t.Parallel()
	for path, want := range map[string]ErrorKind{
		"kpv-messages.json":     KindReserved,
		"KPV-Messages.JSON":     KindReserved,
		"sub/kpv-messages.json": "",
		"pipeline.yaml":         "",
	} {
		if got := CheckStagedPath(path); got != want {
			t.Errorf("CheckStagedPath(%q) = %q, want %q", path, got, want)
		}
	}
	if IsPipelineFile(MessagesFileName) {
		t.Errorf("kpv-messages.json is not the pipeline file")
	}
}

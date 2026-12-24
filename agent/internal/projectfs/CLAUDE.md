# internal/projectfs

The agent's only door to the filesystem (`agent/CLAUDE.md` has the test that
holds that). The package comment in `guard.go` explains the two decisions it
rests on: paths are resolved on their real path, and every operation goes
through a held `*os.Root` descriptor, so the kernel refuses anything that
leaves a root.

- `Guard` holds the authorized roots and performs operations through them; it
  never hands out a path to open
- `Browser` is read-only browsing of the authorized roots plus the home
  directory (`browse.go`, at most `MaxListing` entries)
- `Roots` (#63) is the user's set of project roots, kept in step with a file.
  `Roots.Authorize` and `Roots.Revoke` go through `Guard.Authorize` and
  `Guard.Revoke` on the guard the `Browser` shares, so a root is browsable the
  moment it is authorized
- a `Path` taken before `Guard.Revoke` or `Guard.Close` stops working
  (`Path.usable`); an operation already past that check finishes
  (`revoke_test.go`)
- `Path.Pin` (`pin.go`, `pin_test.go`) holds a directory open by its own
  descriptor, walked one name at a time without following links (a link or a
  swap is `changed`); Paths from it keep reaching that directory when it is
  renamed or replaced, and stop with `forbidden` on revoke or `Close`.
  `changed` also covers a directory that opens but cannot be searched (read
  without execute: its `Stat(".")` fails); a caller that must tell that from
  a swap `Lstat`s the name again, as `internal/catalog`'s list and open do
  (#48, `TestADirectoryThatCannotBeSearchedOpensUnreadableAsTheListShowsIt`)
- `Path.OpenForRead` (#80) opens a file for reading by the name in its
  (pinned) directory without following a symbolic link in the last
  component and without blocking on whatever is there: it describes the
  file first (`link` if it is a link), opens `O_RDONLY|O_NONBLOCK|O_NOFOLLOW`
  (`openNonblock`, `openNoFollow` in the per-platform `nonblock_*.go` and
  `nofollow_*.go` files, held to `syscall`'s values by their tests), and
  refuses any opened file that is not the file described, by
  `os.SameFile` and kind of file (`link`, `notRegularFile` or `changed`,
  `errors.go`). The identity check is what keeps the promise where
  `os.Root` will not: Root resolves a final link that stays inside the
  root itself and ignores a caller's `O_NOFOLLOW`, so the flag alone
  handed out the link's target on unix; the check refuses it, closed,
  before anything is handed out. A FIFO that was already there comes back
  as a file, opened at once where O_NONBLOCK exists, and is the caller's
  to refuse by its `Stat`. Where a platform has neither flag
  (`openNoFollow` is 0, every non-unix platform today) the kernel open
  can follow and wait as any open can; the description and identity
  checks still refuse a link described as such and any different file
  opened, so the window left there is an open that waits before the
  check, not a different file handed out. Tests: `openforread_test.go`,
  `openforread_unix_test.go`, `nofollow_test.go`; the caller that needs
  this is `internal/catalog`'s `readIn` (#80)
- a Path that is not from a pin walks its name again on every operation
  (`pin.go`'s `PinnedDir` comment). `Resolve` follows a link already on the
  given path, and an ancestor swapped for a link after `Resolve` redirects a
  relative-target link and makes an absolute-target one `forbidden`. A caller
  that needs `changed` for every link or swap compares the given path with
  `Real()` and makes `Pin` its first disk operation after `Resolve`
  (`internal/secrets/files.go`, `TestALinkInThePipelinePathIsRefusedChanged`;
  #16 and #23 each failed QA on this)
- a directory swapped between the check and the open is refused as `changed`,
  never followed (`os.SameFile`; `toctou_test.go`,
  `TestADirectorySwappedBetweenTheCheckAndTheOpenIsRefused`), and so is a link
  that changes between `Resolve`'s `Lstat` and `Readlink`
  (`TestALinkThatChangesBeforeItIsReadIsRefusedAsChanged`)

Project roots (`roots.go`, `store.go`, tests in `roots_test.go`, `gone_test.go`)

- a root is a readable directory strictly inside home. Outside home is
  `forbidden` whatever is there; `/`, home and anything above home are
  `tooBroad`; inside home a missing path is `notFound`, a file `notDirectory`,
  an unreadable directory `unreadable`. A link authorizes its real target, and
  the real path is what is answered and stored
- a directory inside or containing a stored root is `overlaps`, naming that
  root. A directory holding the agent's store is `forbidden`
- the store is `os.UserConfigDir()/kpv/roots.json`, chosen by `storeFile` in
  `agent/cmd/agent/main.go` (no config directory: roots last as long as the
  process). It is `{"version": 1, "roots": [...]}` and never the token,
  written atomically as `0600` in a `0700` directory. A corrupt or unreadable
  store is logged by kind, the agent starts with no roots, and it is moved to
  `roots.json.corrupt-<UTC time>` before anything is written; if it cannot be
  moved, nothing is written over it and an authorization answers `io`
- `OpenPrivateFile(roots, name)` (`private.go`, #24) hands out another file of the
  agent's own in the store's directory (the connection store), with the same
  read, move-aside and atomic `0600` write as the roots store; the directory
  is made `0700` on every write whatever the umask. Being in that directory
  is what keeps it outside every root. No store: it is nil. A function, not a
  `Roots` method, so a holder of `Roots` (httpapi) cannot reach it
- `OpenPrivateScratch(roots, name)` (`scratch.go`, #25) is the private
  scratch directory beside those stores: a directory `<store dir>/<name>/`
  for short-lived files that must reach a container runtime by path. It is
  the one part of this package that answers a path rather than bytes
  (`WriteFile`, `MakeDirectory`, `Remove`), built only from caller-chosen
  plain names, 0700 on every write and 0600 for files, and never gone through
  when it is a symbolic link. The connectivity probe keeps its build context
  and 0600 credential env file there; the directory sits outside every root
  and the probe removes what it wrote
- `OpenPrivateTree(roots, name)` (`private.go`, #43) is the private-tree
  authorization beside it: a directory `<store dir>/<name>/` of flat files
  (`File`, `Names`, `Remove`), each a `PrivateFile` of at most
  `MaxPrivateTreeFile` (64 MiB) with the same read, move-aside and atomic
  write; the tree and the store directory above it are made `0700` on every
  write, files `0600`. `internal/workcopy` keeps its working copies and
  snapshots in `os.UserConfigDir()/kpv/workcopies/` through it. The rule that
  a directory holding the store cannot be a root covers it, so it is never
  inside a project. No store: nil. `Names` leaves out hidden (temporary) and
  moved-aside files. A tree directory that is a symbolic link or not a
  directory is never gone through (`plainDirectory`, checked before every
  read, write, `MkdirAll`, `Chmod`, move-aside, listing and removal): reads
  answer unreadable and the rest `io`, so a link planted at the tree cannot
  make the agent write inside a project
  (`TestAPrivateTreeThatIsASymbolicLinkIsNeverGoneThrough`)
- every stored root is checked again at startup, and again whenever something
  asks about it: every list, every authorize, every browse that lands in it
  (#67). One that is gone is `notFound`, `notDirectory` or `unreadable`; another
  directory at its path is `changed`. It is released from the guard at once,
  stays listed unavailable with its reason, and is available again only after
  an authorize of its path or a restart, never by being looked at. Watching the
  filesystem is not done; `internal/workcopy`'s apply and restore ask about
  the root again right before they write (#43), through `catalog.Files`
- logs carry kinds, never a path
- tests pass `OpenRoots` a scratch store file; nothing here reads the real one

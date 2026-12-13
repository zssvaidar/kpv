//go:build !unix

package projectfs

// openNoFollow is zero where there is no O_NOFOLLOW flag to pass: a plain
// read open is used instead, and Path.OpenForRead's comment and
// CLAUDE.md say what window that leaves.
const openNoFollow = 0

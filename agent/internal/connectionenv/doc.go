// Package connectionenv maps the connection a pipeline's Kafka source and
// destination block name onto the environment variables the generated
// runtimes read (#68, slice 1 of its grooming split).
//
// It resolves each side's connection name separately against the store (#24),
// turns the record into that side's entries of the variable table (#89,
// internal/runtimecontract, which spells every name; no name is spelled
// here), and hands the result to the merged .env write (#23,
// internal/secrets) as a set of keys to set and a set of keys to remove. It
// writes nothing itself: every file access is the secrets package's, through
// the path guard (#6).
//
// What it refuses, each with an *Error naming a variable, a block or a
// connection and never a value, is in CLAUDE.md. Deploy (#32) calls Apply
// and builds no environment of its own; it is not this package's caller yet.
package connectionenv

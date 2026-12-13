package connectionenv

import (
	"errors"
	"strings"

	"github.com/zssvaidar/kpv/agent/internal/secrets"
)

// Kind says what an Error is about, so a caller branches on a value rather
// than on the wording of a message.
type Kind string

const (
	// KindConnectionNotFound is a block naming a connection the store does
	// not have. Nothing is written for either side, and no value a user set
	// by hand stands in for it.
	KindConnectionNotFound Kind = "connectionNotFound"
	// KindBootstrapMissing is a block that names no connection while the
	// .env has no bootstrap variable for its side, so the runtime would stop
	// with a configuration error. Nothing is written.
	KindBootstrapMissing Kind = "bootstrapMissing"
	// KindReservedName is one of the side's variable names set by a line
	// outside the marker block while that side names a connection, or listed
	// in the pipeline's runtimeConfiguration.environmentVariableNames. The
	// user's line is never changed; whether the mapping found it before or
	// after its write is in CLAUDE.md.
	KindReservedName Kind = "reservedName"
	// KindInvalidValue is a value the mapping will not put in one
	// environment variable: empty, carrying a line feed, a carriage return or
	// a NUL byte, or one the connection schema would refuse. It fails closed,
	// naming the variable and never the value.
	KindInvalidValue Kind = "invalidValue"
	// KindUnknownSide is a side that is neither runtimecontract.Source nor
	// runtimecontract.Destination. There is no third side.
	KindUnknownSide Kind = "unknownSide"
	// KindEnvRefused is a read or write of the .env the secrets package
	// refused or could not do. Its own problems, which name files, lines and
	// keys and never a value, are in Problems and in the wrapped error.
	KindEnvRefused Kind = "envRefused"
)

// Error is a mapping this package refused. It names a variable, a block and a
// connection, and never a value, because every value it handles may be a
// credential.
type Error struct {
	Kind Kind
	// BlockID is the id of the block the refusal is about, when it is about
	// one.
	BlockID string
	// Connection is the connection name the block names, when the refusal is
	// about one.
	Connection string
	// Variable is the environment variable the refusal is about, when it is
	// about one.
	Variable string
	// Problems are the secrets problems of a KindEnvRefused.
	Problems []secrets.Problem
	// Reason says which rule a KindInvalidValue broke, in words that name no
	// value.
	Reason string
	cause  error
}

func (e *Error) Error() string {
	var out strings.Builder
	out.WriteString("connection environment: ")
	switch e.Kind {
	case KindConnectionNotFound:
		out.WriteString("block " + e.BlockID + " names the connection " + e.Connection +
			", which the agent does not have")
	case KindBootstrapMissing:
		out.WriteString("block " + e.BlockID + " names no connection and " + e.Variable +
			" is not set in " + secrets.EnvFile)
	case KindReservedName:
		if e.Connection == "" {
			// The pipeline reserved the name for a block naming no
			// connection, so the message lists it there rather than
			// saying the block names a connection.
			out.WriteString(e.Variable + " is reserved for this mapping and block " +
				e.BlockID + " lists it in runtimeConfiguration.environmentVariableNames; it was not resolved")
		} else {
			out.WriteString(e.Variable + " is reserved for this mapping and is set elsewhere while block " +
				e.BlockID + " names a connection; it was not overwritten")
		}
	case KindInvalidValue:
		out.WriteString(e.Variable + " cannot be written for block " + e.BlockID + ": " + e.Reason)
	case KindUnknownSide:
		out.WriteString("there is no side but SOURCE and DESTINATION")
	case KindEnvRefused:
		out.WriteString(secrets.EnvFile + " could not be read or written")
		if e.cause != nil {
			out.WriteString(": " + e.cause.Error())
		}
	default:
		out.WriteString(string(e.Kind))
	}
	return out.String()
}

// Unwrap returns the secrets error behind a KindEnvRefused, so
// secrets.Error, its kinds and the guard's kinds are reachable with
// errors.As. Its message names files, lines and keys, never a value.
func (e *Error) Unwrap() error { return e.cause }

// KindOf answers the Kind of err, or "" when it is not this package's.
func KindOf(err error) Kind {
	var own *Error
	if errors.As(err, &own) {
		return own.Kind
	}
	return ""
}

package boxplace

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
)

// ErrTokenNotMarshaled is what encoding a Token as JSON or text returns: a
// record write, a log of a struct or an error that carries a token fails
// closed rather than writing it.
var ErrTokenNotMarshaled = errors.New("boxplace: a place token is never encoded")

// tokenRedacted is what every formatting of a Token prints.
const tokenRedacted = "[redacted]"

// Token is the credential of one derived place: the harness makes it, keeps it
// in memory in the open place's value, and presents it to the box server once, at
// connect. The server is given only its Verifier. It prints as [redacted] in
// every formatting and refuses to be encoded, so a struct, an error or a
// panic value that holds one cannot carry it into a log, a record or a model.
// The zero value is no token.
//
// The value is behind a pointer to an unexported struct, so that fmt, which cannot
// call a method on a value it reaches through an unexported field, shows an
// enclosing struct's Token as at most a pointer address, never the token.
type Token struct{ s *tokenValue }

type tokenValue struct{ v string }

// tokenBytes is the size of a token's randomness.
const tokenBytes = 32

// MintToken makes a token from 32 bytes of r, base64url encoded; nil r is
// crypto/rand. It is the only constructor.
func MintToken(r io.Reader) (Token, error) {
	if r == nil {
		r = rand.Reader
	}
	b := make([]byte, tokenBytes)
	if _, err := io.ReadFull(r, b); err != nil {
		return Token{}, fmt.Errorf("boxplace: making a place token: %w", err)
	}
	return Token{s: &tokenValue{v: base64.RawURLEncoding.EncodeToString(b)}}, nil
}

// IsZero says there is no token.
func (t Token) IsZero() bool { return t.s == nil || t.s.v == "" }

// Verifier is the lowercase hex SHA-256 of the token, the only form the box
// server is given (derive and reissue). It is not the token, but is no more
// to be shown to a model than one: it is kept to the same places.
func (t Token) Verifier() string {
	sum := sha256.Sum256([]byte(t.Reveal()))
	return hex.EncodeToString(sum[:])
}

// Reveal is the token, for the one connect that presents it (ConnectDerived).
// A grep for it finds every use.
func (t Token) Reveal() string {
	if t.s == nil {
		return ""
	}
	return t.s.v
}

func (Token) String() string                 { return tokenRedacted }
func (Token) GoString() string               { return tokenRedacted }
func (Token) Format(f fmt.State, _ rune)     { _, _ = io.WriteString(f, tokenRedacted) }
func (Token) LogValue() slog.Value           { return slog.StringValue(tokenRedacted) }
func (Token) MarshalJSON() ([]byte, error)   { return nil, ErrTokenNotMarshaled }
func (Token) MarshalText() ([]byte, error)   { return nil, ErrTokenNotMarshaled }
func (Token) MarshalBinary() ([]byte, error) { return nil, ErrTokenNotMarshaled }

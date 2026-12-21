package boxplace

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

// fixed is a source of randomness that gives the same bytes each time.
func fixed(b byte) *bytes.Reader { return bytes.NewReader(bytes.Repeat([]byte{b}, 64)) }

func TestAMintedTokenIsMadeOfTheInjectedRandomness(t *testing.T) {
	a, err := MintToken(fixed(7))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := MintToken(fixed(7))
	c, _ := MintToken(fixed(8))
	if a.Reveal() != b.Reveal() || a.Reveal() == c.Reveal() {
		t.Errorf("tokens do not follow the source: %q %q %q", a.Reveal(), b.Reveal(), c.Reveal())
	}
	if len(a.Reveal()) != 43 || strings.ContainsAny(a.Reveal(), "+/=") {
		t.Errorf("a token is 32 bytes as base64url without padding: %q", a.Reveal())
	}
	sum := sha256.Sum256([]byte(a.Reveal()))
	if a.Verifier() != hex.EncodeToString(sum[:]) {
		t.Errorf("verifier %q is not the hex SHA-256 of the token", a.Verifier())
	}
	if !(Token{}).IsZero() || a.IsZero() {
		t.Error("the zero value is no token, and a minted one is")
	}
	if _, err := MintToken(bytes.NewReader([]byte{1, 2})); err == nil {
		t.Error("a source that gives too few bytes made a token")
	}
	if d, err := MintToken(nil); err != nil || d.IsZero() {
		t.Errorf("the default source: %v", err)
	}
}

type holder struct {
	Name  string
	Token Token
	Ptr   *Token
}

func TestATokenNeverFormatsOrEncodesAsItself(t *testing.T) {
	tok, _ := MintToken(fixed(9))
	secret := tok.Reveal()
	h := holder{"x", tok, &tok}
	values := []any{tok, &tok, h, &h, []Token{tok}, map[string]Token{"k": tok}, fmt.Errorf("wrapped: %w", errors.New(fmt.Sprint(tok)))}
	for _, v := range values {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%d"} {
			if got := fmt.Sprintf(verb, v); strings.Contains(got, secret) || strings.Contains(got, tok.Verifier()) {
				t.Errorf("%s of %T shows the token: %s", verb, v, got)
			}
		}
	}
	if got := fmt.Sprintf("%v %+v %#v %s %q", tok, tok, tok, tok, tok); got != strings.Repeat("[redacted] ", 4)+"[redacted]" {
		t.Errorf("formats as %q", got)
	}
	var buf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&buf, nil))
	log.Info("place", "token", tok, "holder", h, slog.Any("p", &tok))
	log.LogAttrs(context.Background(), slog.LevelInfo, "group", slog.Group("g", slog.Any("t", tok)))
	if strings.Contains(buf.String(), secret) || !strings.Contains(buf.String(), "[redacted]") {
		t.Errorf("slog wrote %s", buf.String())
	}
	buf.Reset()
	text := slog.New(slog.NewTextHandler(&buf, nil))
	text.Info("place", "token", tok, "holder", h)
	if strings.Contains(buf.String(), secret) {
		t.Errorf("slog text wrote %s", buf.String())
	}
	for _, v := range values[:5] {
		out, err := json.Marshal(v)
		if err == nil || strings.Contains(string(out), secret) || !errors.Is(err, ErrTokenNotMarshaled) {
			t.Errorf("json.Marshal(%T) = %q, %v: want the named error and no token", v, out, err)
		}
	}
	if b, err := tok.MarshalText(); err == nil || b != nil || !errors.Is(err, ErrTokenNotMarshaled) {
		t.Errorf("MarshalText = %q, %v", b, err)
	}
	if b, err := tok.MarshalJSON(); err == nil || b != nil || !errors.Is(err, ErrTokenNotMarshaled) {
		t.Errorf("MarshalJSON = %q, %v", b, err)
	}
}

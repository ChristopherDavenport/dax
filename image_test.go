package dax

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentconsole/console"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/internal/clipboard"
)

// fakeImager is controls that attach images.
type fakeImager struct {
	fakeControls
	asked []string
}

func (f *fakeImager) Image(_ context.Context, path string) (*openresponses.InputImage, error) {
	f.asked = append(f.asked, path)
	if strings.Contains(path, "bad") {
		return nil, errors.New("not \x1b[2Jan image")
	}
	return &openresponses.InputImage{ImageURL: "data:image/png;base64,AA=="}, nil
}

// #166: @path.png in a typed line attaches the image to the person's
// message, once however often it is named; a word that is no image
// name is text; an image that cannot be attached sends nothing, said
// cleaned. Over dax attach the line goes as typed.
func TestATypedLineAttachesItsImages(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := &fakeImager{}
	items, err := typedItems(ctx, f, "fix this @/tmp/form.png, see @/tmp/form.png. and @notes.txt or me@x.png", nil)
	if err != nil {
		t.Fatal(err)
	}
	msg, ok := items[0].(*openresponses.Message)
	if !ok || len(items) != 1 || len(msg.Content) != 2 || msg.Role != openresponses.RoleUser {
		t.Fatalf("items %#v", items)
	}
	if _, ok := msg.Content[1].(*openresponses.InputImage); !ok {
		t.Errorf("content %#v", msg.Content)
	}
	if len(f.asked) != 1 || f.asked[0] != "/tmp/form.png" {
		t.Errorf("asked for %q", f.asked)
	}
	if _, err := typedItems(ctx, f, "@bad.png", nil); err == nil || strings.Contains(err.Error(), "\x1b") {
		t.Errorf("a bad image: %q", err)
	}
	if items, _ := typedItems(ctx, &fakeControls{}, "@/tmp/form.png", nil); len(items[0].(*openresponses.Message).Content) != 1 {
		t.Error("over attach an image was attached")
	}
}

func (f *fakeImager) ImageData(_ context.Context, data []byte) (*openresponses.InputImage, error) {
	f.asked = append(f.asked, "bytes:"+string(data))
	return &openresponses.InputImage{ImageURL: "data:image/png;base64,AA=="}, nil
}

// A paste is the clipboard's image, checked by the session; a
// clipboard with no image, or none dax can read here, is no
// attachment, so the client pastes the text; a read that fails, or an
// image the session refuses, is said. Over dax attach, whose controls
// take no image as bytes, nothing is offered.
// Serial: it sets readClipboard.
func TestAPasteIsTheClipboardsImage(t *testing.T) {
	ctx := context.Background()
	var clip []byte
	var clipErr error
	old := readClipboard
	readClipboard = func(context.Context) ([]byte, error) { return clip, clipErr }
	t.Cleanup(func() { readClipboard = old })

	f := &fakeImager{}
	paste := pasteImage(f)
	clip = []byte("png")
	a, ok, err := paste(ctx)
	if err != nil || !ok || a.Kind != "image" || a.Part == nil || strings.Join(f.asked, ",") != "bytes:png" {
		t.Errorf("an image: %+v %v %v, asked %q", a, ok, err, f.asked)
	}
	for _, none := range []error{clipboard.ErrNoImage, clipboard.ErrNoReader} {
		clip, clipErr = nil, none
		if _, ok, err := paste(ctx); ok || err != nil {
			t.Errorf("%v: %v %v, want no attachment and no error", none, ok, err)
		}
	}
	clipErr = errors.New("powershell.exe: exit status 1")
	if _, ok, err := paste(ctx); ok || err == nil {
		t.Errorf("a failed read: %v %v", ok, err)
	}
	if pasteImage(&fakeOnlyFiles{}) != nil || pasteImage(&fakeControls{}) != nil {
		t.Error("controls that take no image as bytes were offered a paste")
	}
}

// A line with pasted images sends the client's content, each image at
// its reference, and any @path.png after it.
func TestALineWithPastedImages(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := &fakeImager{}
	img := &openresponses.InputImage{ImageURL: "data:image/png;base64,BB=="}
	l := console.Line{Text: "see [image #1] and @shot.png", Attachments: []console.Attached{{Ref: "[image #1]", Kind: "image", Part: img}}}
	sub, err := submitLine(nil, f, func() {})(ctx, l)
	if err != nil {
		t.Fatal(err)
	}
	msg := sub.Prompt[0].(*openresponses.Message)
	if len(msg.Content) != 4 || msg.Content[1] != img || msg.Content[0].(*openresponses.InputText).Text != "see [image #1]" {
		t.Errorf("content %#v", msg.Content)
	}
	if _, ok := msg.Content[3].(*openresponses.InputImage); !ok || strings.Join(f.asked, ",") != "shot.png" {
		t.Errorf("the @path image: %#v, asked %q", msg.Content[3], f.asked)
	}
}

// fakeOnlyFiles is controls that attach image files alone.
type fakeOnlyFiles struct{ fakeControls }

func (f *fakeOnlyFiles) Image(context.Context, string) (*openresponses.InputImage, error) {
	return &openresponses.InputImage{ImageURL: "data:image/png;base64,AA=="}, nil
}

// fakeBoth is controls that attach images and whose server "team"
// offers resources.
type fakeBoth struct {
	fakeMentions
	asked []string
}

func (f *fakeBoth) Image(_ context.Context, path string) (*openresponses.InputImage, error) {
	f.asked = append(f.asked, path)
	return &openresponses.InputImage{ImageURL: "data:image/png;base64,AA=="}, nil
}

func (f *fakeBoth) IsMCPMention(word string) bool { return strings.HasPrefix(word, "@team:") }

// A mention of a server's resource whose URI ends as an image's name
// does is the server's, never a path: @team:shot.png attaches the
// resource and reads no file; a name no server has stays a path.
func TestAnMCPMentionWinsOverAnImagePath(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := &fakeBoth{}
	items, err := typedItems(ctx, f, "see @team:shot.png and @other:x.png", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Errorf("%d items, want the line and the resource", len(items))
	}
	if len(f.asked) != 1 || f.asked[0] != "other:x.png" {
		t.Errorf("images asked for: %q, want only other:x.png", f.asked)
	}
}

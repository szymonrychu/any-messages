package ragpush_test

import (
	"flag"
	"maps"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/szymonrychu/any-messages/internal/messages"
	"github.com/szymonrychu/any-messages/internal/ragpush"
)

var update = flag.Bool("update", false, "rewrite testdata")

var at = time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)

func archived(kind string) messages.Channel {
	done := at.Add(time.Hour)
	return messages.Channel{ID: 12, Name: "build", Topic: "release v1", State: messages.StateArchived, Kind: kind,
		CreatedBy: "owner", CreatedAt: at, ArchivedAt: &done}
}

func conversation() []messages.Message {
	return []messages.Message{
		{ID: 1, SenderName: "owner", SenderKind: messages.SenderPerson, SenderAdmin: true, Body: "Ship it?", Mentions: []string{"session:s1"}, CreatedAt: at},
		{ID: 2, SenderName: "kagent/implementor", SenderKind: messages.SenderAgent, Body: "Done.\n\nTests pass.", ReplyTo: 1, Hop: 1, Mentions: []string{}, CreatedAt: at.Add(time.Minute)},
	}
}

func TestArchivedChannelRendersOneDocument(t *testing.T) {
	files := ragpush.Render(ragpush.Input{Tenant: "default", Channel: archived(messages.KindChannel), Messages: conversation()})
	if len(files) != 1 || files[0].Path != "channels/c12.md" {
		t.Fatalf("files %+v", files)
	}
	if want := map[string]string{"msg_tenant": "default", "msg_channel": "c12", "msg_channel_name": "build"}; !maps.Equal(files[0].Meta, want) {
		t.Fatalf("meta %v, want %v", files[0].Meta, want)
	}
	if *update {
		if err := os.WriteFile("testdata/archived.md", []byte(files[0].Body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile("testdata/archived.md")
	if err != nil {
		t.Fatal(err)
	}
	if files[0].Body != string(want) {
		t.Fatalf("body differs from testdata/archived.md:\n%s", files[0].Body)
	}
}

func TestDMAndOpenChannelsRenderNothing(t *testing.T) {
	open := archived(messages.KindChannel)
	open.State, open.ArchivedAt = messages.StateOpen, nil
	for _, c := range []messages.Channel{archived(messages.KindDM), open} {
		if files := ragpush.Render(ragpush.Input{Tenant: "default", Channel: c, Messages: conversation()}); len(files) != 0 {
			t.Fatalf("%s %s rendered %d files", c.Kind, c.State, len(files))
		}
	}
}

func TestOverOneMiBSplitsIntoPartsTheFirstAtTheSinglePath(t *testing.T) {
	var ms []messages.Message
	for i := 1; i <= 100; i++ {
		ms = append(ms, messages.Message{ID: messages.MessageID(i), SenderName: "owner", SenderKind: messages.SenderPerson,
			Body: strings.Repeat("x", 16<<10), CreatedAt: at})
	}
	files := ragpush.Render(ragpush.Input{Tenant: "default", Channel: archived(messages.KindChannel), Messages: ms})
	if len(files) != 2 || files[0].Path != "channels/c12.md" || files[1].Path != "channels/c12/part-2.md" {
		t.Fatalf("paths %v", paths(files))
	}
	for _, f := range files {
		if len(f.Body) > ragpush.MaxPart {
			t.Fatalf("%s is %d bytes", f.Path, len(f.Body))
		}
	}
	if n := strings.Count(files[0].Body, "\n### m") + strings.Count(files[1].Body, "\n### m"); n != 100 {
		t.Fatalf("%d messages across parts, want 100", n)
	}
}

func paths(fs []ragpush.File) (out []string) {
	for _, f := range fs {
		out = append(out, f.Path)
	}
	return out
}

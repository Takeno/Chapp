package telegram

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"

	"chapp/core"
	"github.com/gotd/td/bin"
	gotd "github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/peers"
	"github.com/gotd/td/telegram/updates"
	"github.com/gotd/td/telegram/user"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

func rpcTestProvider(t *testing.T, invoke gotd.InvokeFunc) *Provider {
	t.Helper()
	cache := &peers.InmemoryCache{}
	client, err := user.New(42, "fixture", user.Options{
		Client: gotd.Options{
			FileDCRegularOnly: true,
			Middlewares: []gotd.Middleware{gotd.MiddlewareFunc(func(tg.Invoker) gotd.InvokeFunc {
				return invoke
			})},
		},
		Peers: peers.Options{Cache: cache},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	storage := updates.NewFileStorage(filepath.Join(t.TempDir(), "updates.json"))
	if err := storage.SetUserAccessHash(context.Background(), client.ID(), 42, 70); err != nil {
		t.Fatal(err)
	}
	if err := storage.SetChannelAccessHash(context.Background(), client.ID(), 42, 71); err != nil {
		t.Fatal(err)
	}
	return &Provider{connection: &connection{client: client, cache: cache, storage: storage}}
}

func TestMarkReadUsesMaximumValidMessageAndNativeMethod(t *testing.T) {
	var requests []bin.Encoder
	provider := rpcTestProvider(t, func(_ context.Context, input bin.Encoder, output bin.Decoder) error {
		requests = append(requests, input)
		switch output := output.(type) {
		case *tg.MessagesAffectedMessages:
			*output = tg.MessagesAffectedMessages{Pts: 18, PtsCount: 1}
		case *tg.BoolBox:
			output.Bool = &tg.BoolTrue{}
		default:
			return fmt.Errorf("unexpected response %T", output)
		}
		return nil
	})
	for _, chat := range []string{"user:42", "chat:42", "channel:42"} {
		batch := []core.Message{
			{ChatID: chat, ID: "102"},
			{ChatID: chat, ID: "89"},
			{ChatID: chat, ID: "2147483648"},
			{ChatID: chat, ID: "0"},
			{ChatID: chat, ID: "dummy"},
			{ChatID: chat, ID: "200", Outgoing: true},
			{ChatID: "user:999", ID: "300"},
		}
		if err := provider.MarkRead(context.Background(), chat, batch); err != nil {
			t.Fatal(err)
		}
	}
	want := []bin.Encoder{
		&tg.MessagesReadHistoryRequest{Peer: &tg.InputPeerUser{UserID: 42, AccessHash: 70}, MaxID: 102},
		&tg.MessagesReadHistoryRequest{Peer: &tg.InputPeerChat{ChatID: 42}, MaxID: 102},
		&tg.ChannelsReadHistoryRequest{Channel: &tg.InputChannel{ChannelID: 42, AccessHash: 71}, MaxID: 102},
	}
	if !reflect.DeepEqual(requests, want) {
		t.Errorf("unexpected read requests: %v", requests)
	}
}

func TestMarkReadCannotAcknowledgeAnInvalidBatch(t *testing.T) {
	provider := rpcTestProvider(t, func(context.Context, bin.Encoder, bin.Decoder) error {
		t.Fatal("invalid batch reached Telegram")
		return nil
	})
	if err := provider.MarkRead(t.Context(), "chat:42", nil); err != nil {
		t.Fatal(err)
	}
	err := provider.MarkRead(t.Context(), "chat:42", []core.Message{{ID: "-1"}, {ID: "xyz"}, {ID: "0"}})
	if err == nil {
		t.Fatal("nonempty batch acknowledged without any valid Telegram ID")
	}
}

func TestAvatarDownloadsSmallPhotoForEachPeerType(t *testing.T) {
	ctx := context.Background()
	fixture := []byte{0xff, 0xd8, 0xff, 0xd9}
	var requests []*tg.InputPeerPhotoFileLocation
	provider := rpcTestProvider(t, func(_ context.Context, input bin.Encoder, output bin.Decoder) error {
		req := input.(*tg.UploadGetFileRequest)
		requests = append(requests, req.Location.(*tg.InputPeerPhotoFileLocation))
		output.(*tg.UploadFileBox).File = &tg.UploadFile{Type: &tg.StorageFileJpeg{}, Bytes: fixture}
		return nil
	})
	cache := provider.connection.cache
	if err := cache.SaveUsers(ctx,
		&tg.User{ID: 42, Photo: &tg.UserProfilePhoto{PhotoID: 120, DCID: 4}},
		&tg.User{ID: 44, Photo: &tg.UserProfilePhotoEmpty{}},
	); err != nil {
		t.Fatal(err)
	}
	if err := provider.connection.storage.SetUserAccessHash(ctx, provider.connection.client.ID(), 44, 75); err != nil {
		t.Fatal(err)
	}
	if err := cache.SaveChats(ctx, &tg.Chat{ID: 42, Photo: &tg.ChatPhoto{PhotoID: 121, DCID: 4}}); err != nil {
		t.Fatal(err)
	}
	if err := cache.SaveChannels(ctx, &tg.Channel{ID: 42, Photo: &tg.ChatPhoto{PhotoID: 122, DCID: 5}}); err != nil {
		t.Fatal(err)
	}
	for _, chat := range []string{"user:42", "chat:42", "channel:42"} {
		data, err := provider.Avatar(ctx, chat)
		if err != nil || !bytes.Equal(data, fixture) {
			t.Fatalf("avatar for %s returned %d bytes, error %v", chat, len(data), err)
		}
	}
	if data, err := provider.Avatar(ctx, "user:44"); err != nil || data != nil {
		t.Fatalf("missing avatar returned %d bytes, error %v", len(data), err)
	}
	want := []*tg.InputPeerPhotoFileLocation{
		{Peer: &tg.InputPeerUser{UserID: 42, AccessHash: 70}, PhotoID: 120},
		{Peer: &tg.InputPeerChat{ChatID: 42}, PhotoID: 121},
		{Peer: &tg.InputPeerChannel{ChannelID: 42, AccessHash: 71}, PhotoID: 122},
	}
	if !reflect.DeepEqual(requests, want) {
		t.Errorf("unexpected avatar requests: %v", requests)
	}
}

func TestAvatarUsesPhotoHashFromPartialGroupSender(t *testing.T) {
	ctx := context.Background()
	fixture := []byte{0xff, 0xd8, 0xff, 0xd9}
	sender := &tg.User{ID: 55, Min: true, Photo: &tg.UserProfilePhoto{PhotoID: 123}}
	sender.SetAccessHash(96)
	var location tg.InputFileLocationClass
	provider := rpcTestProvider(t, func(_ context.Context, input bin.Encoder, output bin.Decoder) error {
		switch request := input.(type) {
		case *tg.UsersGetUsersRequest:
			return tgerr.New(400, "USER_ID_INVALID")
		case *tg.UploadGetFileRequest:
			location = request.Location
			output.(*tg.UploadFileBox).File = &tg.UploadFile{Type: &tg.StorageFileJpeg{}, Bytes: fixture}
			return nil
		default:
			return fmt.Errorf("unexpected avatar request %T", request)
		}
	})
	provider.connection.rememberAvatarHint(tg.Entities{Users: map[int64]*tg.User{55: sender}}, &tg.PeerUser{UserID: 55})
	data, err := provider.Avatar(ctx, "user:55")
	if err != nil || !bytes.Equal(data, fixture) {
		t.Fatalf("partial sender's avatar returned %d bytes, error %v", len(data), err)
	}
	want := &tg.InputPeerPhotoFileLocation{Peer: &tg.InputPeerUser{UserID: 55, AccessHash: 96}, PhotoID: 123}
	if !reflect.DeepEqual(location, want) {
		t.Errorf("unexpected partial sender avatar location %+v", location)
	}
	location = nil
	if data, err := provider.Avatar(ctx, "user:56"); err != nil || data != nil || location != nil {
		t.Fatalf("unresolvable sender returned %d bytes, location %v, error %v", len(data), location, err)
	}
}

package telegram

import (
	"chapp/core"
	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
)

func protectedTelegramChat(entities tg.Entities, peer tg.PeerClass) bool {
	switch value := peer.(type) {
	case *tg.PeerChat:
		if chat := entities.Chats[value.ChatID]; chat != nil {
			return chat.Noforwards
		}
	case *tg.PeerChannel:
		if channel := entities.Channels[value.ChannelID]; channel != nil {
			return channel.Noforwards
		}
	}
	return false
}

func unsupportedTelegramMedia(message *tg.Message, capturePayload bool) *core.UnsupportedMessage {
	media := message.Media
	if media == nil || message.TTLPeriod != 0 || message.Noforwards || len(message.RestrictionReason) != 0 {
		return nil
	}

	switch native := media.(type) {
	case *tg.MessageMediaEmpty, *tg.MessageMediaWebPage, *tg.MessageMediaPhoto, *tg.MessageMediaDocument:
		// Photos and documents without a usable native attachment are unavailable.
		return nil
	case *tg.MessageMediaUnsupported:
		if native == nil {
			return nil
		}
	case *tg.MessageMediaGeo:
		if native == nil || !telegramGeoPoint(native.Geo) {
			return nil
		}
	case *tg.MessageMediaGeoLive:
		if native == nil || !telegramGeoPoint(native.Geo) {
			return nil
		}
	case *tg.MessageMediaVenue:
		if native == nil || !telegramGeoPoint(native.Geo) {
			return nil
		}
	case *tg.MessageMediaStory:
		if native == nil || native.ID <= 0 || chatID(native.Peer) == "" {
			return nil
		}
	case *tg.MessageMediaPoll:
		if native == nil || native.Poll.ID == 0 {
			return nil
		}
	default:
		if media.Zero() {
			return nil
		}
	}

	unsupported := &core.UnsupportedMessage{Kind: media.TypeName()}
	if capturePayload && diagnosticMediaAllowed(media, 0) {
		var buffer bin.Buffer
		if err := media.Encode(&buffer); err == nil {
			unsupported.Payload = buffer.Raw()
		}
	}
	return unsupported
}

func telegramGeoPoint(point tg.GeoPointClass) bool {
	geo, ok := point.(*tg.GeoPoint)
	return ok && geo != nil
}

// An unsupported item can contain media governed by separate access rules.
func diagnosticMediaAllowed(media tg.MessageMediaClass, depth int) bool {
	if depth > 16 {
		return false
	}
	switch native := media.(type) {
	case *tg.MessageMediaStory, *tg.MessageMediaPaidMedia, *tg.MessageMediaVideoStream:
		return false
	case *tg.MessageMediaPhoto:
		if native == nil || native.TTLSeconds != 0 {
			return false
		}
		photo, ok := native.Photo.(*tg.Photo)
		return ok && photo != nil && photo.ID != 0
	case *tg.MessageMediaDocument:
		if native == nil || native.TTLSeconds != 0 {
			return false
		}
		document, ok := native.Document.(*tg.Document)
		return ok && document != nil && document.ID != 0
	case *tg.MessageMediaPoll:
		if native == nil || !diagnosticMediaAllowed(native.AttachedMedia, depth+1) ||
			!diagnosticMediaAllowed(native.Results.SolutionMedia, depth+1) {
			return false
		}
		for _, answer := range native.Poll.Answers {
			if value, ok := answer.(*tg.PollAnswer); ok && value != nil && !diagnosticMediaAllowed(value.Media, depth+1) {
				return false
			}
		}
	}
	return true
}

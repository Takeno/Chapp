package whatsapp

import (
	"strings"

	"chapp/core"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

func unsupportedMessage(evt *events.Message, content *waE2E.Message) (*core.UnsupportedMessage, string, *waE2E.ContextInfo) {
	source := evt.SourceWebMsg
	if content == nil || strings.TrimSpace(evt.Info.ID) == "" || evt.Info.Timestamp.Unix() <= 0 ||
		source.GetMessageStubType() != waWeb.WebMessageInfo_UNKNOWN ||
		source.GetEphemeralDuration() > 0 || source.GetEphemeralExpirationTimestamp() > 0 ||
		unavailableDiagnosticContent(content) || content.GetProtocolMessage() != nil ||
		content.GetReactionMessage() != nil || content.GetEncReactionMessage() != nil {
		return nil, "", nil
	}

	native := content.ProtoReflect()
	var field protoreflect.FieldDescriptor
	var subtype protoreflect.Message
	onlyUnknown, multiple := true, false
	native.Range(func(candidate protoreflect.FieldDescriptor, value protoreflect.Value) bool {
		switch candidate.Name() {
		case "messageContextInfo", "senderKeyDistributionMessage", "fastRatchetKeySenderKeyDistributionMessage":
		default:
			onlyUnknown = false
		}
		if unsupportedContentField(candidate.Name()) {
			if field != nil {
				multiple = true
				return false
			}
			field, subtype = candidate, value.Message()
		}
		return true
	})
	if multiple {
		return nil, "", nil
	}
	if field == nil {
		if onlyUnknown && hasUnknownMessageContent(native.GetUnknown()) {
			return &core.UnsupportedMessage{Kind: "unknownMessage", Payload: append([]byte(nil), native.GetUnknown()...)}, "", nil
		}
		return nil, "", nil
	}

	var quote *waE2E.ContextInfo
	if withContext, ok := subtype.Interface().(interface{ GetContextInfo() *waE2E.ContextInfo }); ok {
		quote = withContext.GetContextInfo()
	}
	clean := proto.Clone(subtype.Interface()).ProtoReflect()
	if !sanitizeDiagnosticContent(clean) || proto.Size(clean.Interface()) == 0 {
		return nil, "", nil
	}
	payload := &waE2E.Message{}
	payload.ProtoReflect().Set(field, protoreflect.ValueOfMessage(clean))
	wire, err := proto.Marshal(payload)
	if err != nil {
		wire = nil
	}
	var caption string
	if withCaption, ok := subtype.Interface().(interface{ GetCaption() string }); ok {
		caption = firstText(withCaption.GetCaption())
	}
	if field.Name() == "locationMessage" {
		caption = firstText(content.GetLocationMessage().GetComment())
	}
	return &core.UnsupportedMessage{Kind: string(field.Name()), Payload: wire}, caption, quote
}

func unsupportedContentField(name protoreflect.Name) bool {
	// WhatsApp's Message also contains transport keys, sync state, and updates.
	// Only known user content qualifies, including types the adapter can't render yet.
	switch name {
	case "contactMessage", "contactsArrayMessage", "locationMessage", "liveLocationMessage",
		"highlyStructuredMessage", "templateMessage", "templateButtonReplyMessage",
		"productMessage", "orderMessage", "listMessage", "listResponseMessage",
		"buttonsMessage", "buttonsResponseMessage", "interactiveMessage", "interactiveResponseMessage",
		"sendPaymentMessage", "requestPaymentMessage", "invoiceMessage", "paymentInviteMessage",
		"paymentReminderMessage", "splitPaymentMessage", "groupInviteMessage", "requestPhoneNumberMessage",
		"pollCreationMessage", "pollCreationMessageV2", "pollCreationMessageV3",
		"pollCreationMessageV4", "pollCreationMessageV5", "pollCreationMessageV6",
		"scheduledCallCreationMessage", "eventMessage", "eventInviteMessage",
		"commentMessage", "newsletterAdminInviteMessage", "newsletterFollowerInviteMessageV2",
		"stickerPackMessage", "audioStickerMessage", "albumMessage",
		"richResponseMessage", "questionMessage", "questionReplyMessage", "questionResponseMessage",
		"musicMessage", "requestLocationMessage":
		return true
	default:
		return false
	}
}

func unavailableDiagnosticContent(message *waE2E.Message) bool {
	context := message.GetMessageContextInfo()
	return message.GetEphemeralMessage() != nil || message.GetViewOnceMessage() != nil ||
		message.GetViewOnceMessageV2() != nil || message.GetViewOnceMessageV2Extension() != nil ||
		message.GetConditionalRevealMessage() != nil || message.GetLimitSharingMessage() != nil ||
		message.GetSecretEncryptedMessage() != nil || message.GetPlaceholderMessage() != nil ||
		context.GetLimitSharing().GetSharingLimited() || context.GetLimitSharingV2().GetSharingLimited()
}

// Remove message secrets and embedded quote snapshots from the cloned content.
// A private attachment can also appear inside another message, such as a template.
func sanitizeDiagnosticContent(message protoreflect.Message) bool {
	nestedMessage := false
	switch value := message.Interface().(type) {
	case *waE2E.Message:
		if unavailableDiagnosticContent(value) {
			return false
		}
		nestedMessage = true
	case interface{ GetViewOnce() bool }:
		if value.GetViewOnce() {
			return false
		}
	}
	var strip []protoreflect.FieldDescriptor
	allowed := true
	message.Range(func(field protoreflect.FieldDescriptor, value protoreflect.Value) bool {
		if nestedMessage {
			switch field.Name() {
			case "senderKeyDistributionMessage", "fastRatchetKeySenderKeyDistributionMessage",
				"deviceSentMessage", "protocolMessage", "messageHistoryBundle", "messageHistoryNotice",
				"groupRootKeyShare", "rootSecretDistributeMessage":
				strip = append(strip, field)
				return true
			}
		}
		switch {
		case field.IsMap():
			if field.MapValue().Kind() == protoreflect.MessageKind {
				value.Map().Range(func(_ protoreflect.MapKey, item protoreflect.Value) bool {
					allowed = sanitizeDiagnosticContent(item.Message())
					return allowed
				})
			}
		case field.Kind() != protoreflect.MessageKind:
		case field.IsList():
			for i := 0; i < value.List().Len() && allowed; i++ {
				allowed = sanitizeDiagnosticContent(value.List().Get(i).Message())
			}
		default:
			switch context := value.Message().Interface().(type) {
			case *waE2E.ContextInfo:
				allowed = context.GetExpiration() == 0
				strip = append(strip, field)
			case *waE2E.MessageContextInfo:
				strip = append(strip, field)
			default:
				allowed = sanitizeDiagnosticContent(value.Message())
			}
		}
		return allowed
	})
	for _, field := range strip {
		message.Clear(field)
	}
	return allowed
}

func hasUnknownMessageContent(raw []byte) bool {
	hasContent := false
	for len(raw) != 0 {
		_, kind, tagSize := protowire.ConsumeTag(raw)
		if tagSize < 0 || kind != protowire.BytesType {
			return false
		}
		content, size := protowire.ConsumeBytes(raw[tagSize:])
		if size < 0 {
			return false
		}
		hasContent = hasContent || len(content) != 0
		raw = raw[tagSize+size:]
	}
	return hasContent
}

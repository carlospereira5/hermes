package whatsapp

import (
	"context"
	"fmt"
	"log"
	"os"

	"github.com/mdp/qrterminal/v3"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"
	"google.golang.org/protobuf/proto"
	_ "modernc.org/sqlite"
)

type MessageHandler func(sender types.JID, senderName, text string)

type Client struct {
	wa    *whatsmeow.Client
	onMsg MessageHandler
}

func New(dbPath string, onMsg MessageHandler) (*Client, error) {
	ctx := context.Background()
	// Use _pragma=foreign_keys(1) for modernc.org/sqlite
	dsn := fmt.Sprintf("file:%s?_pragma=foreign_keys(1)", dbPath)
	container, err := sqlstore.New(ctx, "sqlite", dsn, waLog.Noop)
	if err != nil {
		return nil, fmt.Errorf("store: %w", err)
	}
	device, err := container.GetFirstDevice(ctx)
	if err != nil {
		return nil, fmt.Errorf("device: %w", err)
	}
	if device == nil {
		device = container.NewDevice()
	}

	c := &Client{onMsg: onMsg}
	c.wa = whatsmeow.NewClient(device, waLog.Noop)
	c.wa.AddEventHandler(c.handleEvent)
	return c, nil
}

// Connect links to WhatsApp.
func (c *Client) Connect(ctx context.Context) error {
	return c.wa.Connect()
}

func (c *Client) handleEvent(evt interface{}) {
	switch v := evt.(type) {
	case *events.QR:
		fmt.Println("Scan the QR code below to link WhatsApp:")
		qrterminal.Generate(v.Codes[0], qrterminal.L, os.Stdout)

	case *events.Message:
		if v.Info.IsFromMe || v.Message == nil {
			return
		}
		text := extractText(v.Message)
		if text == "" {
			return
		}
		name := v.Info.PushName
		if name == "" {
			name = v.Info.Sender.User
		}
		c.onMsg(v.Info.Sender, name, text)

	case *events.PairSuccess:
		log.Printf("WhatsApp paired successfully as %s", v.ID)

	case *events.LoggedOut:
		log.Printf("WhatsApp logged out (reason: %v) — delete hermes.db and re-run to re-pair", v.Reason)
	}
}

func extractText(msg *waE2E.Message) string {
	if t := msg.GetConversation(); t != "" {
		return t
	}
	if ext := msg.GetExtendedTextMessage(); ext != nil {
		return ext.GetText()
	}
	return ""
}

func (c *Client) Send(to types.JID, text string) error {
	_, err := c.wa.SendMessage(context.Background(), to, &waE2E.Message{
		Conversation: proto.String(text),
	})
	return err
}

func (c *Client) Disconnect() {
	c.wa.Disconnect()
}

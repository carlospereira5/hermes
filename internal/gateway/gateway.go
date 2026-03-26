package gateway

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"

	"github.com/neopilot/hermes/internal/modem"
	"github.com/neopilot/hermes/internal/whatsapp"
	"go.mau.fi/whatsmeow/types"
)

type Gateway struct {
	modem        modem.Gateway
	wa           *whatsapp.Client
	myNumber     string
	contactsFile string

	mu        sync.RWMutex
	nameToJID map[string]types.JID // lowercase name → JID
	jidToName map[string]string    // JID string → display name
}

func New(m modem.Gateway, myNumber, contactsFile string) *Gateway {
	g := &Gateway{
		modem:        m,
		myNumber:     myNumber,
		contactsFile: contactsFile,
		nameToJID:    make(map[string]types.JID),
		jidToName:    make(map[string]string),
	}
	g.loadContacts()
	return g
}

func (g *Gateway) loadContacts() {
	data, err := os.ReadFile(g.contactsFile)
	if err != nil {
		return // file doesn't exist yet
	}
	var raw map[string]string
	if err := json.Unmarshal(data, &raw); err != nil {
		log.Printf("contacts: failed to parse %s: %v", g.contactsFile, err)
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	for name, jidStr := range raw {
		jid, err := types.ParseJID(jidStr)
		if err != nil {
			log.Printf("contacts: invalid JID %q for %q: %v", jidStr, name, err)
			continue
		}
		g.nameToJID[strings.ToLower(name)] = jid
		g.jidToName[jid.String()] = name
	}
	log.Printf("contacts: loaded %d contact(s) from %s", len(g.nameToJID), g.contactsFile)
}

func (g *Gateway) saveContacts() {
	g.mu.RLock()
	raw := make(map[string]string, len(g.nameToJID))
	for name, jid := range g.nameToJID {
		raw[name] = jid.String()
	}
	g.mu.RUnlock()
	data, _ := json.MarshalIndent(raw, "", "  ")
	if err := os.WriteFile(g.contactsFile, data, 0600); err != nil {
		log.Printf("contacts: failed to save: %v", err)
	}
}

func (g *Gateway) SetWhatsApp(wa *whatsapp.Client) {
	g.wa = wa
}

// OnWhatsApp is called by the WhatsApp client for every incoming message.
func (g *Gateway) OnWhatsApp(sender types.JID, senderName, text string) {
	name := senderName
	if name == "" {
		name = sender.User
	}

	g.mu.Lock()
	g.nameToJID[strings.ToLower(name)] = sender
	g.jidToName[sender.String()] = name
	g.mu.Unlock()

	g.saveContacts()

	sms := fmt.Sprintf("[%s] %s", name, text)
	log.Printf("WhatsApp from %s → SMS: %q", name, sms)
	if err := g.modem.Send(g.myNumber, sms); err != nil {
		log.Printf("modem send error: %v", err)
	}
}

// Run blocks, listening for SMS replies from the dumbphone and routing them to WhatsApp.
func (g *Gateway) Run() {
	for sms := range g.modem.Incoming() {
		g.onSMS(sms)
	}
	log.Println("modem channel closed")
}

// onSMS processes an SMS received on the modem.
func (g *Gateway) onSMS(sms modem.SMS) {
	if !sameNumber(sms.From, g.myNumber) {
		return
	}

	log.Printf("SMS from dumbphone: %q", sms.Body)

	name, text, ok := parseReply(sms.Body)
	if !ok {
		log.Printf("  → unrecognized format, expected: Name) message")
		return
	}

	g.mu.RLock()
	jid, found := g.nameToJID[strings.ToLower(name)]
	knownContacts := make([]string, 0, len(g.nameToJID))
	for k := range g.nameToJID {
		knownContacts = append(knownContacts, k)
	}
	g.mu.RUnlock()

	if !found {
		log.Printf("  → unknown contact %q — known: %v", name, knownContacts)
		return
	}

	log.Printf("  → forwarding to WhatsApp [%s]: %q", name, text)
	if err := g.wa.Send(jid, text); err != nil {
		log.Printf("  → WhatsApp send error: %v", err)
	}
}

func parseReply(text string) (name, message string, ok bool) {
	idx := strings.Index(text, ")")
	if idx < 1 {
		return "", "", false
	}
	name = strings.TrimSpace(text[:idx])
	message = strings.TrimSpace(text[idx+1:])
	if name == "" || message == "" {
		return "", "", false
	}
	return name, message, true
}

func sameNumber(a, b string) bool {
	return strings.TrimLeft(a, "+0") == strings.TrimLeft(b, "+0")
}

package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/neopilot/hermes/internal/config"
	"github.com/neopilot/hermes/internal/gateway"
	"github.com/neopilot/hermes/internal/modem"
	"github.com/neopilot/hermes/internal/whatsapp"
)

func main() {
	cfgPath := "config.yaml"
	if len(os.Args) > 1 {
		cfgPath = os.Args[1]
	}

	cfg, err := config.Load(cfgPath)
	if err != nil {
		log.Fatalf("config: %v", err)
	}

	sms, err := initModem(cfg)
	if err != nil {
		log.Fatalf("modem: %v", err)
	}
	defer sms.Close()

	gw := gateway.New(sms, cfg.Gateway.MyNumber, "contacts.json")

	wa, err := whatsapp.New(cfg.WhatsApp.DBPath, gw.OnWhatsApp)
	if err != nil {
		log.Fatalf("whatsapp: %v", err)
	}
	defer wa.Disconnect()

	gw.SetWhatsApp(wa)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if err := wa.Connect(ctx); err != nil {
		log.Fatalf("whatsapp connect: %v", err)
	}
	log.Println("WhatsApp connected")

	go gw.Run()

	log.Printf("Hermes running — relaying WhatsApp ↔ SMS for %s", cfg.Gateway.MyNumber)

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	<-sig
	log.Println("shutting down")
}

func initModem(cfg *config.Config) (modem.Gateway, error) {
	switch cfg.Modem.Type {
	case "zte":
		interval := time.Duration(cfg.Modem.PollInterval) * time.Second
		if interval == 0 {
			interval = 3 * time.Second
		}
		log.Printf("modem: ZTE MF937 at http://%s (poll every %s)", cfg.Modem.Host, interval)
		return modem.NewZTE(cfg.Modem.Host, cfg.Modem.Password, interval)
	case "at", "":
		log.Printf("modem: AT serial on %s at %d baud", cfg.Modem.Port, cfg.Modem.BaudRate)
		return modem.New(cfg.Modem.Port, cfg.Modem.BaudRate)
	default:
		log.Fatalf("unknown modem type %q — use \"zte\" or \"at\"", cfg.Modem.Type)
		return nil, nil
	}
}

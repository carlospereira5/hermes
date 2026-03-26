# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Commands

```bash
# Build
go build -o hermes ./cmd/hermes

# Run (with optional config path, defaults to config.yaml)
go run ./cmd/hermes [config.yaml]

# Format
go fmt ./...

# Vet
go vet ./...
```

No Makefile or test suite exists yet.

## Architecture

Hermes is a bidirectional SMS ↔ WhatsApp bridge. It lets a dumbphone (no data) receive WhatsApp messages as SMS and reply via SMS back to WhatsApp.

### Message flows

- **WhatsApp → SMS**: WhatsApp client receives a message → `gateway.OnWhatsApp()` → formats as `[ContactName] text` → sends via modem
- **SMS → WhatsApp**: Modem polls for incoming SMS → parses `Name) text` → looks up WhatsApp JID in memory map → sends via WhatsApp client

### Component map

| Package | Role |
|---|---|
| `cmd/hermes/` | Entry point: loads config, wires components, starts gateway |
| `internal/config/` | YAML config loader |
| `internal/modem/` | SMS transport abstraction (`Gateway` interface) + two implementations: AT serial (`modem.go`) and ZTE MF937 HTTP (`zte.go`) |
| `internal/whatsapp/` | `go.mau.fi/whatsmeow` wrapper; handles pairing, session (SQLite), and message extraction |
| `internal/gateway/` | Routing logic; maintains a name↔JID map (populated at runtime as WhatsApp messages arrive) |

### Important runtime detail

The name↔JID map is built dynamically. A contact must send a WhatsApp message first before Hermes can route SMS replies back to them. This is by design—no static contact list.

### Configuration (`config.yaml`)

```yaml
modem:
  type: zte          # "zte" (HTTP) or "at" (serial)
  host: 192.168.0.1  # ZTE only
  password: ...      # ZTE only
  port: /dev/ttyUSB2 # AT only
  baud_rate: 115200  # AT only
  poll_interval: 3   # seconds

whatsapp:
  db_path: hermes.db # SQLite session store

gateway:
  my_number: "+1..."  # the dumbphone's number
```

### Key dependencies

- `go.mau.fi/whatsmeow` — WhatsApp protocol
- `go.bug.st/serial` — AT serial modem communication
- `modernc.org/sqlite` — SQLite (pure Go, no CGo)
- `gopkg.in/yaml.v3` — config parsing

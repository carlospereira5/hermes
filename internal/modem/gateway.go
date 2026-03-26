package modem

// Gateway abstracts SMS transport so Hermes can run on both serial AT modems
// and HTTP-based devices like the ZTE MF937.
type Gateway interface {
	Send(number, text string) error
	Incoming() <-chan SMS
	Close() error
}

// Incoming implements Gateway for the AT serial modem.
func (m *Modem) Incoming() <-chan SMS {
	return m.incoming
}

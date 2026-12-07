package rpc

func (s MailStatus) Encode(o *Writer) {
	o.Open()
	o.Bool("runOnMail", s.RunOnMail)
	o.Int("pending", int64(s.Pending))
	o.Int("autoTurns", int64(s.AutoTurns))
	o.Str("heldReason", s.HeldReason)
	o.Close()
}

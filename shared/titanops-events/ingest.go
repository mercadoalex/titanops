package events

// Identity is what the receiving core knows about the sender from the channel itself
// (for example the peer certificate of an mTLS connection), never from the event body.
type Identity struct {
	// Authenticated is true only if the core verified the channel.
	Authenticated bool
	// Module is the module name derived from the authenticated identity. It is used only
	// when Authenticated is true.
	Module string
	// Instance is the emitting instance derived from the authenticated identity. It is used
	// only when Authenticated is true. If it is empty, source.instance is cleared: a sender
	// can never name another pod as the emitter.
	Instance string
}

// ApplyIdentity returns a copy of an event received from outside the core, with the claims
// that the wire cannot prove replaced by what the channel proves:
//
//   - TrustLevel is TrustChannelAuthenticated if id.Authenticated, else
//     TrustUnauthenticated. A sender can never get TrustInternal this way, whatever the
//     body says. TrustInternal is set only by code inside the core, on events it built.
//   - If id.Authenticated, Source.Module and Source.Instance are always replaced by id.Module
//     and id.Instance, so an empty id.Instance clears the sender's claim. Otherwise Source
//     stays as sent and is only a claim, marked by trust_level unauthenticated.
//
// Ingest code (F2.2, and the authenticated channel of F3.8) must call this on every event
// from outside the core, and then CheckWire (not plain Check), which also rejects a wire
// "internal" if a code path ever skipped this function. Nothing in this module authenticates a sender:
// until F3.8 delivers a channel identity, callers can only pass Identity{} and every event
// is unauthenticated. The result does not alias the maps and slices of e.
func ApplyIdentity(e Event, id Identity) Event {
	out := e
	out.Evidence = nil
	for _, ev := range e.Evidence {
		out.Evidence = append(out.Evidence, Evidence{Kind: ev.Kind, Summary: ev.Summary, Attributes: cloneMap(ev.Attributes)})
	}
	out.Labels = cloneMap(e.Labels)
	if id.Authenticated {
		out.TrustLevel = TrustChannelAuthenticated
		out.Source.Module = id.Module
		out.Source.Instance = id.Instance
	} else {
		out.TrustLevel = TrustUnauthenticated
	}
	return out
}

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
	// only when Authenticated is true and not empty.
	Instance string
}

// ApplyIdentity returns a copy of an event received from outside the core, with the claims
// that the wire cannot prove replaced by what the channel proves:
//
//   - TrustLevel is TrustChannelAuthenticated if id.Authenticated, else
//     TrustUnauthenticated. A sender can never get TrustInternal this way, whatever the
//     body says. TrustInternal is set only by code inside the core, on events it built.
//   - If id.Authenticated, Source.Module (and Source.Instance, if id.Instance is set) come
//     from id. Otherwise Source stays as sent and is only a claim.
//
// Ingest code (F2.2, and the authenticated channel of F3.8) must call this on every event
// from outside the core, before Validate. Nothing in this module authenticates a sender:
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
		if id.Instance != "" {
			out.Source.Instance = id.Instance
		}
	} else {
		out.TrustLevel = TrustUnauthenticated
	}
	return out
}

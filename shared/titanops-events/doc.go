// Package events defines the neutral TitanOps event: the one shape that crosses
// a module boundary. It has no I/O.
//
// The wire schema lives in proto/titanops/events/v1/events.proto and its Go code in
// gen/. This package adds the domain types (plain Go, no generated code in the
// public API), validation of untrusted events, the protobuf codec and the
// CloudEvents 1.0 mapping.
//
// Incident is the domain type for a group of correlated events. ToEvent maps it to an
// ordinary internal Event (at most 15 linked event ids). NewUUIDv7 makes the v7 ids.
//
// An event is an observation. It is never a command, and every field of an event
// that came from outside the core is untrusted until Validate accepts it.
package events

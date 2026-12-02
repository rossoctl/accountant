package events

// Signal is one client lifecycle signal that the host accepted (docs/events/events.md §8, §6.13).
type Signal struct {
	// Session, User and Tenant are hashed by the module; never sent in clear.
	Session, User, Tenant string

	// Event, Kind and Effect are the enums of §6.13.
	Event, Kind, Effect string
}

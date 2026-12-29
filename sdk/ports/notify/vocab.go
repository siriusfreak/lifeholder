package notify

// SetChannelKind is the open value set of a push channel's kind (ADR 0002 §3). Its keys are the
// channel plugins' (plugins/ntfy, plugins/webhook: each declares its unit id), so the module
// declares only the set. The database checks only the shape; a kind a unit registers still needs
// its contributed ChannelDriver before a channel of it can be created.
const SetChannelKind = "notify_channels.kind"

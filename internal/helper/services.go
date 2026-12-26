package helper

import "context"

// Services controls squirrel's systemd services through the helper, for reconcilers.
type Services struct {
	Client *Client
}

// State reports whether unit is running and whether it starts at boot.
func (s Services) State(ctx context.Context, unit string) (active, enabled bool, err error) {
	var st ServiceStatus
	if err := s.Client.Call(ctx, "service.status", ServiceArgs{Unit: unit}, &st); err != nil {
		return false, false, err
	}
	return st.State == "active", st.Enabled, nil
}

// SetEnabled starts and enables unit, or stops and disables it.
func (s Services) SetEnabled(ctx context.Context, unit string, enabled bool) error {
	op := "service.disable"
	if enabled {
		op = "service.enable"
	}
	return s.Client.Call(ctx, op, ServiceArgs{Unit: unit}, nil)
}

// Start starts a service without waiting for it to finish starting.
func (s Services) Start(ctx context.Context, unit string) error {
	return s.Client.Call(ctx, "service.start", ServiceArgs{Unit: unit}, nil)
}

// Reload asks a service to reload its configuration.
func (s Services) Reload(ctx context.Context, unit string) error {
	return s.Client.Call(ctx, "service.reload", ServiceArgs{Unit: unit}, nil)
}

// Restart restarts a running service, or starts it.
func (s Services) Restart(ctx context.Context, unit string) error {
	return s.Client.Call(ctx, "service.restart", ServiceArgs{Unit: unit}, nil)
}

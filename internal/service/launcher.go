package service

import (
	"context"

	"github.com/cuejack/cuejack/internal/launcher"
)

type peerKey struct{}

// WithPeer carries the pid of the process at the other end of the caller's
// socket connection, as the kernel reports it; 0 when it cannot tell. The
// agent socket sets it; no request field does.
func WithPeer(ctx context.Context, pid int) context.Context {
	return context.WithValue(ctx, peerKey{}, pid)
}

// launcherOf is the launcher of the calling process: the first known app in
// its parent chain, "" when unknown. The caller holds its connection open,
// so its pid is not reused during the read.
func (s *Service) launcherOf(ctx context.Context) string {
	pid, _ := ctx.Value(peerKey{}).(int)
	if pid <= 1 {
		return ""
	}
	find := s.findLauncher
	if find == nil {
		find = launcher.Find
	}
	return find(ctx, pid)
}

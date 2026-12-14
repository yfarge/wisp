//go:build !wisptest

package wispd

import (
	"context"

	"wisp/apps/wispd/internal/server"
	"wisp/lib/domain-platform-events/consumer"
)

// registerTestRoutes serves nothing in a production build.
func registerTestRoutes(*server.Server, *consumer.Dispatcher, func(context.Context), func(context.Context), func(context.Context), func(context.Context)) {
}

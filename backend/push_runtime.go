package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"log/slog"
	"os"
	"strings"
	"time"

	"awasgempa/backend/internal/httpapi"
	"awasgempa/backend/internal/mongostore"
	"awasgempa/backend/internal/push"
)

func pushHosts() []string {
	return strings.Split(os.Getenv("AWG_PUSH_PROVIDER_HOSTS"), ",")
}

func enrollmentOptions(s *mongostore.Store) *httpapi.PushOptions {
	origin := os.Getenv("AWG_PUSH_ORIGIN")
	if origin == "" {
		return nil
	}
	return &httpapi.PushOptions{
		Enabled: os.Getenv("AWG_PUSH_ENROLLMENT") == "on",
		Store:   s, Ready: s.PushReady, ManagedReady: s.PushManagedReady, PublicOrigin: origin,
		PublicKey: os.Getenv("AWG_PUSH_VAPID_PUBLIC_KEY"), EndpointHosts: pushHosts(),
		CanEnroll: func(ctx context.Context) bool {
			c, err := s.PushControl(ctx)
			return err == nil && c.Enabled && c.Generation != "" && c.BaselineRunKey != "" && c.BaselineIntervalEnd.After(c.Cutoff)
		},
	}
}

type dispatchCursor struct{ event, installation, generation string }

func pushTick(ctx context.Context, s *mongostore.Store, w push.Worker, c *dispatchCursor, now time.Time) error {
	control, err := s.PushControl(ctx)
	if err != nil {
		return err
	}
	if !control.Enabled || control.Generation == "" || !control.BaselineIntervalEnd.After(control.Cutoff) {
		*c = dispatchCursor{}
		return nil
	}
	if c.generation != control.Generation {
		*c = dispatchCursor{generation: control.Generation}
	}
	if c.event != "" && c.installation != "" {
		next, err := w.DispatchBatch(ctx, c.event, c.installation)
		if ctx.Err() == nil {
			c.installation = next
		}
		return err
	}
	ids, err := s.PushEventIDs(ctx, control.Generation, now, c.event, 1)
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		c.event = ""
		return nil
	}
	next, err := w.DispatchBatch(ctx, ids[0], "")
	if ctx.Err() == nil {
		c.event, c.installation = ids[0], next
	}
	return err
}

func runPush(ctx context.Context, s *mongostore.Store, log *slog.Logger) string {
	if os.Getenv("AWG_PUSH_SEND") != "on" {
		return "push_worker_explicit_opt_in_required"
	}
	transport, err := push.NewWebPush(os.Getenv("AWG_PUSH_VAPID_PUBLIC_KEY"), os.Getenv("AWG_PUSH_VAPID_PRIVATE_KEY_FILE"), os.Getenv("AWG_PUSH_CONTACT"), pushHosts())
	if err != nil {
		return "invalid_push_worker_configuration"
	}
	startup, cancel := context.WithTimeout(ctx, 5*time.Second)
	err = s.PushReady(startup)
	cancel()
	if err != nil {
		return "push_migration_required"
	}
	worker := push.Worker{Repo: s.PushRepository(), Transport: transport, ConsentVersion: "v1"}
	var cursor dispatchCursor
	instance := base64.RawURLEncoding.EncodeToString(randBytes(32))
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ""
		case now := <-ticker.C:
			tick, done := context.WithTimeout(ctx, 22*time.Second)
			ok, err := s.AcquirePushWorker(tick, instance)
			if ok && err == nil {
				err = pushTick(tick, s, worker, &cursor, now)
			}
			done()
			if err != nil && ctx.Err() == nil {
				log.Warn("push_tick_incomplete")
			}
		}
	}
}

func randBytes(size int) []byte {
	b := make([]byte, size)
	_, _ = rand.Read(b)
	return b
}

func newPushGeneration() string {
	b := randBytes(16)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	const hex = "0123456789abcdef"
	out := make([]byte, 0, 36)
	for i, v := range b {
		if i == 4 || i == 6 || i == 8 || i == 10 {
			out = append(out, '-')
		}
		out = append(out, hex[v>>4], hex[v&15])
	}
	return string(out)
}

package web

import (
	"context"
	"fmt"
	"time"

	"github.com/sethwv/my-sideload-library/internal/connections"
	"github.com/sethwv/my-sideload-library/internal/connections/goodreadsapi"
	"github.com/sethwv/my-sideload-library/internal/tasks"
	"github.com/sethwv/my-sideload-library/internal/users"
)

const (
	goodreadsAPISyncInterval = 24 * time.Hour
	goodreadsAPIRetryDelay   = time.Hour
	goodreadsAPISyncTask     = "goodreads-api-shelf-sync"
)

func (s *Server) RegisterGoodreadsAPITasks(manager *tasks.Manager) {
	manager.Register(tasks.Task{Key: goodreadsAPISyncTask, Name: "Sync Goodreads shelves (Experimental)", Kind: tasks.KindJob, Runnable: true, NextRun: "Daily"}, s.RunGoodreadsAPIShelfSync)
	manager.Register(tasks.Task{Key: "goodreads-api-shelf-sync-scheduler", Name: "Goodreads shelf sync scheduler (Experimental)", Kind: tasks.KindService}, nil)
}

// RunGoodreadsAPIShelfSync uses persisted due times, just like Hardcover. Fetch
// failures never apply partial snapshots and do not stop other accounts.
func (s *Server) RunGoodreadsAPIShelfSync(ctx context.Context) error {
	due, err := s.Users.DueConnectionSources("goodreads", "api", time.Now().Unix())
	if err != nil {
		return fmt.Errorf("load due Goodreads connections: %w", err)
	}
	failures := 0
	for _, connection := range due {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := s.refreshGoodreadsAPIConnection(ctx, connection); err != nil {
			failures++
			s.log().Error("Goodreads shelf refresh failed")
		}
	}
	if failures > 0 {
		return fmt.Errorf("%d Goodreads connection(s) failed to sync", failures)
	}
	return nil
}

func (s *Server) refreshGoodreadsAPIConnection(ctx context.Context, due users.SourceSyncConnection) error {
	unlock := s.lockConnection(due.Username, "goodreads")
	defer unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	// Recheck after obtaining the lock. A queued job must not undo a mode
	// change, disconnect, successful manual sync, or profile replacement.
	eligible, err := s.Users.ConnectionSourceDue("goodreads", "api", due, time.Now().Unix())
	if err != nil {
		return err
	}
	if !eligible {
		return nil
	}
	shelves, err := s.Users.ConnectionShelves(due.Username, "goodreads")
	if err != nil {
		return err
	}
	selected := make([]string, 0)
	for _, shelf := range shelves {
		if shelf.Selected {
			selected = append(selected, shelf.RemoteKey)
		}
	}
	return s.syncGoodreadsAPI(ctx, due.Username, due.RemoteUserID, selected, false)
}

// The caller holds the provider-neutral connection lock from validation through
// persistence. This workflow is shared only by API handlers and the API worker.
func (s *Server) syncGoodreadsAPI(ctx context.Context, username, id string, selected []string, replacing bool) error {
	err := s.applyGoodreadsAPI(ctx, username, id, selected, replacing)
	delay, message := goodreadsAPISyncInterval, ""
	if err != nil {
		delay, message = goodreadsAPIRetryDelay, safeGoodreadsAPIError(err)
	}
	statusErr := s.Users.SetConnectionSyncResult(username, "goodreads", err == nil, time.Now().Add(delay).Unix(), message)
	if err != nil {
		return err
	}
	if statusErr != nil {
		return &goodreadsapi.Error{Message: "Goodreads shelves imported, but sync status could not be saved."}
	}
	return nil
}

func (s *Server) applyGoodreadsAPI(ctx context.Context, username, id string, selected []string, replacing bool) error {
	snapshot, err := s.goodreadsAPISource().Fetch(ctx, id, selected)
	if err != nil {
		return err
	}
	refresh := map[string]bool{}
	available := map[string]bool{}
	for _, shelf := range snapshot.Shelves {
		available[shelf.Key] = true
	}
	for _, key := range selected {
		if !available[key] || refresh[key] {
			return &goodreadsapi.Error{Message: "A selected shelf is unavailable. Discover shelves again."}
		}
		refresh[key] = true
	}
	if !replacing {
		stored, err := s.Users.ConnectionShelves(username, "goodreads")
		if err != nil {
			return err
		}
		for _, shelf := range stored {
			if refresh[shelf.RemoteKey] || !available[shelf.RemoteKey] {
				continue
			}
			items, err := s.Users.ConnectionItems(username, "goodreads", shelf.RemoteKey)
			if err != nil {
				return err
			}
			for _, item := range items {
				snapshot.Items = append(snapshot.Items, connections.Item{ShelfKey: item.RemoteShelfKey, ExternalID: item.ExternalID,
					Title: item.Title, Author: item.Author, ISBN: item.ISBN, AddedAt: item.AddedAt, Position: item.SourcePosition})
			}
		}
	}
	settings := users.ConnectionImportSettings{Mode: "api", RemoteUserID: id, SelectedShelves: selected}
	if err := connections.ReconcileImport(username, "goodreads", snapshot, s.Users, s.DB, settings); err != nil {
		return &goodreadsapi.Error{Message: "Goodreads data was received, but applying shelves failed. Sync again to retry."}
	}
	return nil
}

// queueDueGoodreadsAPIRefresh is a single scheduler pass so due-time and queue
// deduplication behavior can be tested without starting a long-running service.
func (s *Server) queueDueGoodreadsAPIRefresh(now time.Time) error {
	next, err := s.Users.NextConnectionSourceSyncAt("goodreads", "api")
	if err != nil {
		return err
	}
	if next != 0 && next <= now.Unix() && s.Tasks != nil {
		_, _, err = s.Tasks.Enqueue(goodreadsAPISyncTask)
	}
	return err
}

func (s *Server) RunGoodreadsAPIShelfSyncScheduler(ctx context.Context) {
	for ctx.Err() == nil {
		if err := s.queueDueGoodreadsAPIRefresh(time.Now()); err != nil {
			s.log().Error("Goodreads shelf sync scheduler could not queue refresh")
		}
		// Recheck persisted settings regularly so switching back to API mode or
		// changing selections does not wait for another account's daily deadline.
		sleepOrDone(ctx, idlePollInterval)
	}
}

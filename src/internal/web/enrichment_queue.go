package web

import (
	"context"
	"errors"
	"fmt"
	"image"
	"path"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sethwv/my-sideload-library/internal/chaptarr"
	"github.com/sethwv/my-sideload-library/internal/connections"
	"github.com/sethwv/my-sideload-library/internal/hardcover"
	"github.com/sethwv/my-sideload-library/internal/index"
	"github.com/sethwv/my-sideload-library/internal/users"
)

const idlePollInterval = 30 * time.Second

const enrichmentBatchSize = 200

const enrichmentWorkers = 4

// RunEnrichmentQueue gives fresh Chaptarr path matches and provider-connected
// items priority, then uses general Hardcover matching as fallback work.
func (s *Server) RunEnrichmentQueue(ctx context.Context) {
	lastState := ""
	logState := func(state string) {
		s.setEnrichmentQueueState(state)
		if state != lastState {
			s.log().Info("enrichment queue state changed", "state", state)
			lastState = state
		}
	}
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		// Stored provider metadata can resolve against the local library without
		// an active external integration, so always retry those matches first.
		if promoted, err := s.promoteStoredConnectionMatches(); err != nil {
			s.log().Error("enrichment queue: promote stored connection matches")
		} else if promoted > 0 {
			s.log().Error("enrichment queue: promoted stored connection matches")
		}
		if !s.Hardcover.Enabled() && !s.Chaptarr.Enabled() {
			logState("idle, no integrations are enabled")
			sleepOrDone(ctx, idlePollInterval)
			continue
		}
		s.verifyStoredHardcoverMatches(ctx)

		candidates, err := s.DB.BooksNeedingEnrichment(enrichmentBatchSize)
		if err != nil {
			s.log().Error("enrichment queue: list candidates")
			sleepOrDone(ctx, idlePollInterval)
			continue
		}
		connectionCandidates, err := s.Users.ConnectionEnrichmentCandidates(enrichmentBatchSize)
		if err != nil {
			s.log().Error("enrichment queue: list connection candidates")
		}
		coverCandidates, err := s.Users.ConnectionCoverCacheCandidates(enrichmentBatchSize)
		if err != nil {
			s.log().Error("enrichment queue: list connection cover cache candidates")
		}
		if len(candidates) == 0 && len(connectionCandidates) == 0 && len(coverCandidates) == 0 {
			logState("idle, no eligible candidates")
			sleepOrDone(ctx, idlePollInterval)
			continue
		}

		overwriteCover := false
		if settings, err := s.Users.GetIntegrationSettings(); err != nil {
			s.log().Error("enrichment queue: load integration settings")
		} else {
			overwriteCover = settings.HardcoverOverwriteCover
		}

		var chBooks []chaptarr.Book
		var chaptarrRefreshedAt time.Time
		var knownHardcoverMatches map[string]hardcover.Match
		var knownHardcoverDetails map[string]hardcover.Detail
		knownHardcoverLookedUp := false
		waitingForChaptarr := false
		if s.Chaptarr.Enabled() {
			chBooks, chaptarrRefreshedAt = s.Chaptarr.CachedBooks()
			if len(chBooks) > 0 {
				s.backfillHardcoverIDsFromChaptarr(chBooks)
			}
			if chaptarrRefreshedAt.IsZero() || !chaptarrRefreshedAt.Add(chaptarr.DefaultCacheTTL).After(time.Now()) {
				// Chaptarr has precedence over Hardcover, so wait for its catalog
				// before assigning fallback results to local library books.
				chBooks = nil
				candidates = nil
				waitingForChaptarr = true
			}
		}
		if s.Hardcover.Enabled() && chBooks != nil {
			knownHardcoverMatches, knownHardcoverDetails, knownHardcoverLookedUp = s.batchChaptarrHardcoverLookups(ctx, candidates, chBooks)
		}
		logState(fmt.Sprintf("processing %d library, %d connection, and %d cover cache candidates (hardcover=%t chaptarr_cache=%t)", len(candidates), len(connectionCandidates), len(coverCandidates), s.Hardcover.Enabled(), chBooks != nil))

		processedAny := false
		if runEnrichmentWorkers(ctx, coverCandidates, func(ctx context.Context, c users.ConnectionEnrichmentCandidate) bool {
			if err := s.cacheConnectionCover(ctx, c, c.CoverURL); err != nil {
				s.log().Error("enrichment queue: cache connection cover for /")
				s.markConnectionCoverCacheFailure(c, err)
				return false
			}
			return true
		}) {
			processedAny = true
		}
		// Handle deterministic Chaptarr paths before generic matching.
		for _, c := range candidates {
			select {
			case <-ctx.Done():
				return
			default:
			}

			if chBooks == nil || !c.AddedAt.Before(chaptarrRefreshedAt.Truncate(time.Second)) {
				// This file arrived after the snapshot and waits for its refresh.
				continue
			}
			if s.processChaptarrMatch(ctx, c, chBooks, overwriteCover, knownHardcoverMatches, knownHardcoverDetails, knownHardcoverLookedUp) {
				processedAny = true
			} else {
				if err := s.DB.SetChaptarrStatus(c.ID, "no_match"); err != nil {
					s.log().Error("enrichment queue: mark chaptarr no_match failed for book")
				}
			}
		}
		// Finish local-library work before connected ghosts so metadata work for
		// EPUB-backed books are always prioritized.
		hardcoverCandidates := make([]index.EnrichmentCandidate, 0, len(candidates))
		for _, c := range candidates {
			if chBooks != nil && c.AddedAt.Before(chaptarrRefreshedAt.Truncate(time.Second)) {
				if _, matched := chaptarr.MatchByPath(chBooks, c.FilePath); matched {
					continue
				}
			}
			hardcoverCandidates = append(hardcoverCandidates, c)
		}
		if runEnrichmentWorkers(ctx, hardcoverCandidates, func(ctx context.Context, c index.EnrichmentCandidate) bool {
			return s.processHardcoverMatch(ctx, c, overwriteCover)
		}) {
			processedAny = true
		}
		if runEnrichmentWorkers(ctx, connectionCandidates, s.processConnectionHardcoverMatch) {
			processedAny = true
		}

		if !processedAny {
			if waitingForChaptarr {
				logState("waiting for a current Chaptarr catalog")
			}
			sleepOrDone(ctx, idlePollInterval)
		}
	}
}

// runEnrichmentWorkers overlaps request and thumbnail latency while the
// Hardcover client remains the single authority for provider rate limiting.
func runEnrichmentWorkers[T any](ctx context.Context, candidates []T, process func(context.Context, T) bool) bool {
	if len(candidates) == 0 {
		return false
	}
	jobs := make(chan T)
	var processed atomic.Bool
	var workers sync.WaitGroup
	for range min(enrichmentWorkers, len(candidates)) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for candidate := range jobs {
				if process(ctx, candidate) {
					processed.Store(true)
				}
			}
		}()
	}
	for _, candidate := range candidates {
		select {
		case <-ctx.Done():
			close(jobs)
			workers.Wait()
			return processed.Load()
		case jobs <- candidate:
		}
	}
	close(jobs)
	workers.Wait()
	return processed.Load()
}

func (s *Server) processConnectionHardcoverMatch(ctx context.Context, c users.ConnectionEnrichmentCandidate) bool {
	if !s.Hardcover.Enabled() {
		return false
	}
	title := connectionDisplayTitle(c.Title)
	matches, err := s.Hardcover.Search(ctx, title, c.Author, c.ISBN)
	if err != nil {
		s.log().Error("enrichment queue: connection search failed for /")
		if hardcover.Retryable(err) {
			return s.Users.SetConnectionItemEnrichment(c, "", "", "", "", "error") == nil
		}
		return s.Users.SetConnectionItemEnrichment(c, "", "", "", "", "error") == nil
	}
	best, ok := connectionHardcoverMatch(matches, c.ISBN, title, c.Author)
	if !ok {
		return s.Users.SetConnectionItemEnrichment(c, "", "", "", "", "no_match") == nil
	}
	detail, err := s.Hardcover.Detail(ctx, best.ID)
	if err != nil {
		s.log().Error("enrichment queue: connection detail failed for /")
		if hardcover.Retryable(err) {
			return s.Users.SetConnectionItemEnrichment(c, "", "", "", "", "error") == nil
		}
	}
	if err := s.Users.SetConnectionItemEnrichment(c, best.ID, best.Title, strings.Join(best.Authors, ", "), detail.Image, "done"); err != nil {
		s.log().Error("enrichment queue: save connection enrichment")
		return true
	}
	if detail.Image != "" {
		if err := s.cacheConnectionCover(ctx, c, detail.Image); err != nil {
			s.log().Error("enrichment queue: cache connection cover for /")
			s.markConnectionCoverCacheFailure(c, err)
		}
	}
	s.promoteEnrichedConnectionMatch(c, best)
	return true
}

func (s *Server) markConnectionCoverCacheFailure(c users.ConnectionEnrichmentCandidate, err error) {
	if !errors.Is(err, image.ErrFormat) {
		return
	}
	if saveErr := s.Users.SetConnectionItemCoverCacheFailed(c); saveErr != nil {
		s.log().Error("enrichment queue: mark uncached connection cover for /")
	}
}

func (s *Server) cacheConnectionCover(ctx context.Context, c users.ConnectionEnrichmentCandidate, rawURL string) error {
	data, mediaType, err := fetchCover(ctx, rawURL)
	if err != nil {
		return err
	}
	path, err := s.Covers.SaveConnectionCover(c.Username+"\x00"+c.Provider+"\x00"+c.RemoteShelfKey+"\x00"+c.ExternalID, data, mediaType)
	if err != nil {
		return err
	}
	return s.Users.SetConnectionItemCoverPath(c, path)
}

// batchChaptarrHardcoverLookups resolves IDs supplied by Chaptarr together,
// avoiding one Hardcover request per candidate when the IDs are already known.
func (s *Server) batchChaptarrHardcoverLookups(ctx context.Context, candidates []index.EnrichmentCandidate, chBooks []chaptarr.Book) (map[string]hardcover.Match, map[string]hardcover.Detail, bool) {
	ids := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		match, ok := chaptarr.MatchByPath(chBooks, candidate.FilePath)
		if ok && match.HardcoverID != "" {
			ids = append(ids, match.HardcoverID)
		}
	}
	if len(ids) == 0 {
		return nil, nil, true
	}
	matches, details, err := s.Hardcover.GetByIDs(ctx, ids)
	if err != nil {
		s.log().Error("enrichment queue: batch hardcover lookup failed")
		return nil, nil, false
	}
	return matches, details, true
}

func connectionHardcoverMatch(matches []hardcover.Match, isbn, title, author string) (hardcover.Match, bool) {
	isbn = normalizeConnectionISBN(isbn)
	if isbn != "" {
		for _, match := range matches {
			for _, candidateISBN := range match.ISBNs {
				if normalizeConnectionISBN(candidateISBN) == isbn {
					return match, true
				}
			}
		}
	}
	return hardcover.BestConfidentMatch(matches, title, author)
}

func normalizeConnectionISBN(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	return strings.NewReplacer("-", "", " ", "").Replace(value)
}

// promoteEnrichedConnectionMatch lets a metadata match become a library match
// without waiting for the user to re-import the provider snapshot.
func (s *Server) promoteEnrichedConnectionMatch(c users.ConnectionEnrichmentCandidate, match hardcover.Match) {
	s.promoteConnectionMatch(c, match.ID, match.Title, strings.Join(match.Authors, ", "))
}

func (s *Server) promoteStoredConnectionMatches() (int, error) {
	live, replacements, err := s.DB.LibraryIdentityLinks()
	if err != nil {
		return 0, err
	}
	if err := s.Users.RepairConnectionBookLinks(live, replacements); err != nil {
		return 0, err
	}
	candidates, err := s.Users.ConnectionPromotionCandidates(enrichmentBatchSize)
	if err != nil {
		return 0, err
	}
	promoted := 0
	for _, c := range candidates {
		title, author := c.EnrichedTitle, c.EnrichedAuthor
		if title == "" {
			title = connectionDisplayTitle(c.Title)
		}
		if author == "" {
			author = c.Author
		}
		if s.promoteConnectionMatch(c, c.HardcoverID, title, author) {
			promoted++
		}
	}
	return promoted, nil
}

func (s *Server) promoteConnectionMatch(c users.ConnectionEnrichmentCandidate, hardcoverID, title, author string) bool {
	bookID, err := s.DB.FindConnectionBook("hardcover", hardcoverID, c.ISBN, title, author)
	if err != nil {
		s.log().Error("enrichment queue: resolve enriched connection match")
		return false
	}
	if bookID == 0 {
		return false
	}
	if err := s.Users.SetConnectionItemMatch(c.Username, c.Provider, c.RemoteShelfKey, c.ExternalID, bookID); err != nil {
		s.log().Error("enrichment queue: save enriched connection match")
		return false
	}
	shelves, err := s.Users.ConnectionShelves(c.Username, c.Provider)
	if err != nil {
		s.log().Error("enrichment queue: load connection shelves")
		return false
	}
	for _, shelf := range shelves {
		if shelf.RemoteKey != c.RemoteShelfKey || !shelf.Selected {
			continue
		}
		items, err := s.Users.ConnectionItems(c.Username, c.Provider, c.RemoteShelfKey)
		if err != nil {
			s.log().Error("enrichment queue: load connection items")
			return false
		}
		bookIDs := make([]int64, 0, len(items))
		for _, item := range items {
			if item.LocalBookID != 0 {
				bookIDs = append(bookIDs, item.LocalBookID)
			}
		}
		if _, err := s.DB.ReplaceIntegrationShelfBooks(c.Username, c.Provider, c.RemoteShelfKey, connections.IntegrationShelfName(c.Provider, shelf.Name), bookIDs); err != nil {
			s.log().Error("enrichment queue: refresh integration shelf")
		}
		return true
	}
	return true
}

// backfillHardcoverIDsFromChaptarr captures IDs already present in the local
// Chaptarr snapshot. It deliberately performs no Hardcover request.
func (s *Server) backfillHardcoverIDsFromChaptarr(chBooks []chaptarr.Book) {
	books, err := s.DB.BooksMissingHardcoverID(500)
	if err != nil {
		s.log().Error("enrichment queue: list missing hardcover ids")
		return
	}
	for _, book := range books {
		match, ok := chaptarr.MatchByPath(chBooks, book.FilePath)
		if !ok || match.HardcoverID == "" {
			continue
		}
		if err := s.DB.SetHardcoverID(book.ID, match.HardcoverID); err != nil {
			s.log().Error("enrichment queue: backfill hardcover id for book")
		}
	}
}

func (s *Server) processChaptarrMatch(ctx context.Context, c index.EnrichmentCandidate, chBooks []chaptarr.Book, overwriteCover bool, knownHardcoverMatches map[string]hardcover.Match, knownHardcoverDetails map[string]hardcover.Detail, knownHardcoverLookedUp bool) bool {
	if !s.Chaptarr.Enabled() || chBooks == nil {
		return false
	}
	match, ok := chaptarr.MatchByPath(chBooks, c.FilePath)
	if !ok {
		return false
	}

	var hc hardcover.Match
	var hcDetail hardcover.Detail
	if s.Hardcover.Enabled() && match.HardcoverID != "" {
		if knownHardcoverLookedUp {
			hc = knownHardcoverMatches[match.HardcoverID]
			hcDetail = knownHardcoverDetails[match.HardcoverID]
		} else if m, d, err := s.Hardcover.GetByID(ctx, match.HardcoverID); err != nil {
			s.log().Error("enrichment queue: hardcover daisy-chain lookup failed for book")
		} else {
			hc, hcDetail = m, d
		}
	}
	if hc.ID != "" {
		if _, plausible := hardcover.BestConfidentMatch([]hardcover.Match{hc}, match.Title, ""); !plausible || hc.ID != match.HardcoverID {
			hc, hcDetail = hardcover.Match{}, hardcover.Detail{}
		}
	}

	fields := mergeChaptarrFields(match, hc, hcDetail)
	if err := s.DB.ApplyEnrichment(c.ID, fields, index.SourceChaptarr); err != nil {
		s.log().Error("enrichment queue: chaptarr apply enrichment failed for book")
		return true
	}
	if match.HardcoverID != "" {
		if err := s.DB.SetHardcoverID(c.ID, match.HardcoverID); err != nil {
			s.log().Error("enrichment queue: save hardcover id for book")
		}
	}
	if hc.ID != "" && hc.ID == match.HardcoverID {
		if err := s.DB.ConfirmHardcoverMatch(c.ID, hc.ID); err != nil {
			s.log().Error("enrichment queue: confirm hardcover match failed")
		}
	}

	if hcDetail.Image != "" {
		if book, err := s.DB.Get(c.ID); err == nil && book != nil && (overwriteCover || !book.HasCover) {
			if err := s.applyCoverFromURL(ctx, c.ID, hcDetail.Image); err != nil {
				s.log().Error("enrichment queue: chaptarr cover fetch failed for book")
			}
		}
	}

	// A duplicate merge can delete c.ID, so it must run after its cover work.
	if hc.ID != "" {
		if err := s.DB.MergeDuplicateISBN(c.ID, s.LibraryPaths); err != nil {
			s.log().Error("enrichment queue: isbn merge check failed for book")
		}
	}
	return true
}

func (s *Server) processHardcoverMatch(ctx context.Context, c index.EnrichmentCandidate, overwriteCover bool) bool {
	if !s.Hardcover.Enabled() {
		return false
	}

	title := hardcover.CleanTitle(c.Title)
	author := c.Author
	if strings.EqualFold(strings.TrimSpace(author), "unknown") {
		author = ""
	}
	// Folder context is corroborating evidence when an EPUB supplies no
	// author. Do not replace a real author or infer one from a flat filename.
	if author == "" && strings.Count(c.FilePath, "/") >= 2 {
		author = path.Base(path.Dir(path.Dir(c.FilePath)))
	}
	matches, err := s.Hardcover.Search(ctx, title, author, c.Identifier)
	if err != nil {
		s.log().Error("enrichment queue: search failed for book")
		if hardcover.Retryable(err) {
			if err := s.DB.SetEnrichmentRetry(c.ID); err != nil {
				s.log().Error("enrichment queue: defer retry failed for book")
			}
			return true
		}
		if err := s.DB.SetEnrichmentRetry(c.ID); err != nil {
			s.log().Error("enrichment queue: mark error failed for book")
		}
		if err := s.DB.SetHardcoverStatus(c.ID, "error"); err != nil {
			s.log().Error("enrichment queue: mark hardcover error failed for book")
		}
		return true
	}
	best, ok := hardcover.BestConfidentMatch(matches, title, author)
	if !ok {
		if err := s.DB.SetEnrichmentStatus(c.ID, "no_match"); err != nil {
			s.log().Error("enrichment queue: mark no_match failed for book")
		}
		if err := s.DB.SetHardcoverStatus(c.ID, "no_match"); err != nil {
			s.log().Error("enrichment queue: mark hardcover no_match failed for book")
		}
		return true
	}

	var detail hardcover.Detail
	if d, err := s.Hardcover.Detail(ctx, best.ID); err != nil {
		s.log().Error("enrichment queue: detail lookup failed for book")
		if hardcover.Retryable(err) {
			if err := s.DB.SetEnrichmentRetry(c.ID); err != nil {
				s.log().Error("enrichment queue: defer retry failed for book")
			}
			return true
		}
	} else {
		detail = d
	}

	fields := hardcoverMetadataPatch(best, detail)
	if err := s.DB.ApplyEnrichment(c.ID, fields, index.SourceHardcover); err != nil {
		s.log().Error("enrichment queue: apply enrichment failed for book")
		s.DB.SetEnrichmentStatus(c.ID, "error")
		return true
	}
	if err := s.DB.ConfirmHardcoverMatch(c.ID, best.ID); err != nil {
		s.log().Error("enrichment queue: save hardcover id for book")
	}

	if detail.Image != "" {
		if book, err := s.DB.Get(c.ID); err == nil && book != nil && (overwriteCover || !book.HasCover) {
			if err := s.applyCoverFromURL(ctx, c.ID, detail.Image); err != nil {
				s.log().Error("enrichment queue: cover fetch failed for book")
			}
		}
	}

	if err := s.DB.SetEnrichmentStatus(c.ID, "done"); err != nil {
		s.log().Error("enrichment queue: mark done failed for book")
	}
	if best.ID != "" {
		if err := s.DB.MergeDuplicateISBN(c.ID, s.LibraryPaths); err != nil {
			s.log().Error("enrichment queue: isbn merge check failed for book")
		}
	}
	return true
}

// verifyStoredHardcoverMatches uses bounded batches through the existing
// rate-limited client. Only records without an ID need a fresh search, using
// Chaptarr's repaired identity rather than the original noisy EPUB title.
func (s *Server) verifyStoredHardcoverMatches(ctx context.Context) {
	if !s.Hardcover.Enabled() {
		return
	}
	candidates, err := s.DB.BooksNeedingHardcoverVerification(50)
	if err != nil {
		s.log().Error("enrichment queue: list hardcover verification candidates")
		return
	}
	var ids []string
	var valid []index.HardcoverVerification
	for _, c := range candidates {
		if ctx.Err() != nil {
			return
		}
		if c.HardcoverID == "" {
			s.searchMissingHardcoverID(ctx, c)
			continue
		}
		if n, err := strconv.ParseInt(c.HardcoverID, 10, 64); err != nil || n <= 0 {
			if err := s.DB.FailHardcoverVerification(c.BookID, true); err != nil {
				s.log().Error("enrichment queue: reject invalid hardcover id")
			}
			continue
		}
		ids = append(ids, c.HardcoverID)
		valid = append(valid, c)
	}
	if len(ids) == 0 {
		return
	}
	matches, details, lookupErr := s.Hardcover.GetByIDs(ctx, ids)
	for _, c := range valid {
		if ctx.Err() != nil {
			return
		}
		match, found := matches[c.HardcoverID]
		if lookupErr != nil || !found || match.ID != c.HardcoverID {
			if err := s.DB.FailHardcoverVerification(c.BookID, lookupErr == nil); err != nil {
				s.log().Error("enrichment queue: record hardcover verification failure")
			}
			continue
		}
		book, err := s.DB.Get(c.BookID)
		if err != nil || book == nil {
			continue
		}
		if _, plausible := hardcover.BestConfidentMatch([]hardcover.Match{match}, book.Title, ""); !plausible {
			if err := s.DB.FailHardcoverVerification(c.BookID, true); err != nil {
				s.log().Error("enrichment queue: reject unrelated hardcover verification")
			}
			continue
		}
		if err := s.DB.ApplyVerifiedMetadata(c.BookID, c.HardcoverID, hardcoverMetadataPatch(match, details[c.HardcoverID])); err != nil {
			s.log().Error("enrichment queue: apply verified metadata")
			continue
		}
		if err := s.DB.MergeDuplicateISBN(c.BookID, s.LibraryPaths); err != nil {
			s.log().Error("enrichment queue: consolidate verified copies")
		}
	}
}

func (s *Server) searchMissingHardcoverID(ctx context.Context, c index.HardcoverVerification) {
	book, err := s.DB.Get(c.BookID)
	if err != nil || book == nil {
		return
	}
	matches, lookupErr := s.Hardcover.Search(ctx, book.Title, book.Author, book.Identifier)
	if ctx.Err() != nil {
		return
	}
	match, found := hardcover.BestConfidentMatch(matches, book.Title, book.Author)
	if lookupErr != nil || !found {
		if err := s.DB.FailHardcoverVerification(c.BookID, lookupErr == nil); err != nil {
			s.log().Error("enrichment queue: record hardcover search verification failure")
		}
		return
	}
	detail, err := s.Hardcover.Detail(ctx, match.ID)
	if err != nil {
		if ctx.Err() == nil {
			if saveErr := s.DB.FailHardcoverVerification(c.BookID, false); saveErr != nil {
				s.log().Error("enrichment queue: record hardcover detail failure")
			}
		}
		return
	}
	if err := s.DB.SetHardcoverID(c.BookID, match.ID); err != nil {
		s.log().Error("enrichment queue: store verified search id")
		return
	}
	if err := s.DB.ApplyVerifiedMetadata(c.BookID, match.ID, hardcoverMetadataPatch(match, detail)); err != nil {
		s.log().Error("enrichment queue: apply verified search")
		return
	}
	if err := s.DB.MergeDuplicateISBN(c.BookID, s.LibraryPaths); err != nil {
		s.log().Error("enrichment queue: consolidate verified search copies")
	}
}

func sleepOrDone(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

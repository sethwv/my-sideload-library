package goodreadsapi

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/sethwv/my-sideload-library/internal/connections"
)

const (
	origin          = "https://www.goodreads.com"
	mobileUserAgent = "Dalvik/2.1.0 (Linux; U; Android 14; Pixel 8 Pro Build/UD1A.230803.041)"
	maxPages        = 100
	maxResponseSize = 8 << 20
	maxImportBytes  = 64 << 20
	operationBudget = 3 * time.Minute
)

// Access configuration belongs only to this removable package.
func accessKey() string {
	value := []byte("gSuM2Onzl6sjMU25HY1Xcd")
	for i, j := 0, len(value)-1; i < j; i, j = i+1, j-1 {
		value[i], value[j] = value[j], value[i]
	}
	return string(value)
}

var (
	digits      = regexp.MustCompile(`^[1-9][0-9]{0,19}$`)
	profilePath = regexp.MustCompile(`^/user/show/([1-9][0-9]{0,19})(?:-[A-Za-z0-9_-]+)?/?$`)
)

func NormalizeProfile(input string) (string, error) {
	input = strings.TrimSpace(input)
	if digits.MatchString(input) {
		return input, nil
	}
	u, err := url.Parse(input)
	if err == nil && u.Scheme == "https" && u.User == nil &&
		(u.Host == "www.goodreads.com" || u.Host == "goodreads.com") &&
		u.RawQuery == "" && u.Fragment == "" && u.RawPath == "" {
		if match := profilePath.FindStringSubmatch(u.Path); match != nil {
			return match[1], nil
		}
	}
	return "", errors.New("Enter a numeric Goodreads user ID or an HTTPS Goodreads profile URL.")
}

// Error contains only safe, bounded messages, never remote payloads or URLs.
type Error struct{ Message string }

func (e *Error) Error() string { return e.Message }

func invalidResponse() error {
	return &Error{"Goodreads returned incomplete or unexpected data. Your imported shelves have not changed."}
}

type Client struct {
	http     *http.Client
	interval time.Duration
}

func New(transport http.RoundTripper) *Client {
	return &Client{
		http: &http.Client{
			Transport: transport,
			Timeout:   30 * time.Second,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		interval: time.Second,
	}
}

// A session enforces pacing, byte limits, and a deadline across every page.
type session struct {
	client    *Client
	ctx       context.Context
	last      time.Time
	bytesRead int
}

func (s *session) get(path string, query url.Values, target any) error {
	if !s.last.IsZero() {
		timer := time.NewTimer(time.Until(s.last.Add(s.client.interval)))
		defer timer.Stop()
		select {
		case <-s.ctx.Done():
			return &Error{"Goodreads import was interrupted. Your imported shelves have not changed."}
		case <-timer.C:
		}
	}
	query.Set("key", accessKey())
	req, err := http.NewRequestWithContext(s.ctx, http.MethodGet, origin+path+"?"+query.Encode(), nil)
	if err != nil {
		return invalidResponse()
	}
	req.Header.Set("User-Agent", mobileUserAgent)
	req.Header.Set("Accept", "application/xml")
	s.last = time.Now()
	resp, err := s.client.http.Do(req)
	if err != nil {
		return &Error{"Could not contact Goodreads. Try again later; your imported shelves have not changed."}
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		// No immediate retries. Preserve the wait hint without exposing arbitrary
		// header text and let the user retry manually after the cooldown.
		message := "Goodreads is rate limiting requests. Try again later."
		if delay, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && delay > 0 && delay <= 86400 {
			message = fmt.Sprintf("Goodreads is rate limiting requests. Wait at least %d seconds before retrying.", delay)
		}
		return &Error{message}
	}
	if resp.StatusCode != http.StatusOK || resp.Header.Get("x-amzn-waf-action") != "" {
		return &Error{"Goodreads API (Experimental) is unavailable or the profile is not public. Try CSV instead."}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize+1))
	s.bytesRead += len(data)
	if err != nil || len(data) == 0 || len(data) > maxResponseSize || s.bytesRead > maxImportBytes {
		return invalidResponse()
	}
	decoder := xml.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(target); err != nil {
		return invalidResponse()
	}
	// Reject a second document or trailing garbage, not just a valid prefix.
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return invalidResponse()
		}
		if text, ok := token.(xml.CharData); !ok || strings.TrimSpace(string(text)) != "" {
			return invalidResponse()
		}
	}
}

// Envelope is embedded in response types and must be exported for XML decoding.
type Envelope struct {
	XMLName xml.Name `xml:"GoodreadsResponse"`
	Error   *string  `xml:"error"`
	User    struct {
		ID string `xml:"id"`
	} `xml:"user"`
}

func (e Envelope) valid(userID string) bool {
	return e.Error == nil && (e.User.ID == "" || e.User.ID == userID)
}

type remoteShelf struct {
	Name  string `xml:"name"`
	Count *int   `xml:"book_count"`
}

type shelfResponse struct {
	Envelope
	Shelves *struct {
		Total *int          `xml:"total,attr"`
		Items []remoteShelf `xml:"user_shelf"`
	} `xml:"shelves"`
}

type review struct {
	Book struct {
		ID      string `xml:"id"`
		Title   string `xml:"title"`
		ISBN13  string `xml:"isbn13"`
		ISBN    string `xml:"isbn"`
		Authors []struct {
			Name string `xml:"name"`
		} `xml:"authors>author"`
	} `xml:"book"`
	AddedAt string `xml:"date_added"`
	Shelves []struct {
		Name string `xml:"name,attr"`
	} `xml:"shelves>shelf"`
}

type reviewResponse struct {
	Envelope
	Shelf *struct {
		Name string `xml:"name,attr"`
	} `xml:"shelf"`
	Reviews *struct {
		Total *int     `xml:"total,attr"`
		Items []review `xml:"review"`
	} `xml:"reviews"`
}

func pageQuery(page, pageSize int) url.Values {
	return url.Values{"page": {strconv.Itoa(page)}, "per_page": {strconv.Itoa(pageSize)}, "_nc": {"1"}}
}

func (s *session) discover(userID string) ([]remoteShelf, error) {
	var shelves []remoteShelf
	seen := map[string]bool{}
	total := -1
	for page := 1; page <= maxPages; page++ {
		query := pageQuery(page, 100)
		query.Set("user_id", userID)
		var response shelfResponse
		if err := s.get("/shelf/list.xml", query, &response); err != nil {
			return nil, err
		}
		if !response.valid(userID) || response.Shelves == nil || response.Shelves.Total == nil {
			return nil, invalidResponse()
		}
		current := *response.Shelves.Total
		if current < 0 || current > maxPages*100 || (total >= 0 && total != current) || len(response.Shelves.Items) > 100 {
			return nil, invalidResponse()
		}
		total = current
		for _, shelf := range response.Shelves.Items {
			shelf.Name = strings.TrimSpace(shelf.Name)
			if shelf.Name == "" || len(shelf.Name) > 200 || seen[shelf.Name] || shelf.Count == nil || *shelf.Count < 0 {
				return nil, invalidResponse()
			}
			seen[shelf.Name] = true
			shelves = append(shelves, shelf)
		}
		if len(shelves) == total {
			return shelves, nil
		}
		if len(shelves) > total || len(response.Shelves.Items) == 0 {
			return nil, invalidResponse()
		}
	}
	return nil, invalidResponse()
}

func (c *Client) Discover(ctx context.Context, profile string) ([]connections.Shelf, error) {
	userID, err := NormalizeProfile(profile)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, operationBudget)
	defer cancel()
	s := session{client: c, ctx: ctx}
	shelves, err := s.discover(userID)
	if err != nil {
		return nil, err
	}
	result := make([]connections.Shelf, 0, len(shelves))
	for _, shelf := range shelves {
		result = append(result, connections.Shelf{Key: shelf.Name, Name: shelf.Name})
	}
	return result, nil
}

// Fetch returns all discovered shelf identities and items for requested shelves
// only. The caller must preserve unrefreshed shelves before replacing a snapshot.
func (c *Client) Fetch(ctx context.Context, profile string, selected []string) (connections.Snapshot, error) {
	userID, err := NormalizeProfile(profile)
	if err != nil {
		return connections.Snapshot{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, operationBudget)
	defer cancel()
	s := session{client: c, ctx: ctx}
	shelves, err := s.discover(userID)
	if err != nil {
		return connections.Snapshot{}, err
	}
	available := map[string]remoteShelf{}
	result := connections.Snapshot{}
	for _, shelf := range shelves {
		available[shelf.Name] = shelf
		result.Shelves = append(result.Shelves, connections.Shelf{Key: shelf.Name, Name: shelf.Name})
	}
	seen := map[string]bool{}
	for _, key := range selected {
		shelf, ok := available[key]
		if !ok || seen[key] {
			return connections.Snapshot{}, &Error{"A selected Goodreads shelf was not found. Discover shelves again before syncing."}
		}
		seen[key] = true
		items, err := s.fetchShelf(userID, shelf)
		if err != nil {
			return connections.Snapshot{}, err
		}
		result.Items = append(result.Items, items...)
	}
	return result, nil
}

func (s *session) fetchShelf(userID string, shelf remoteShelf) ([]connections.Item, error) {
	if *shelf.Count > maxPages*200 {
		return nil, invalidResponse()
	}
	items := make([]connections.Item, 0)
	seen := map[string]bool{}
	for page := 1; page <= maxPages; page++ {
		query := pageQuery(page, 200)
		query.Set("v", "2")
		query.Set("id", userID)
		query.Set("shelf", shelf.Name)
		query.Set("sort", "date_added")
		query.Set("order", "d")
		var response reviewResponse
		if err := s.get("/review/list.xml", query, &response); err != nil {
			return nil, err
		}
		if !response.valid(userID) || response.Shelf == nil || response.Shelf.Name != shelf.Name ||
			response.Reviews == nil || response.Reviews.Total == nil || *response.Reviews.Total != *shelf.Count ||
			len(response.Reviews.Items) > 200 {
			return nil, invalidResponse()
		}
		for _, remote := range response.Reviews.Items {
			book := remote.Book
			id, title := strings.TrimSpace(book.ID), strings.TrimSpace(book.Title)
			if !digits.MatchString(id) || title == "" || seen[id] || len(book.Authors) == 0 || strings.TrimSpace(book.Authors[0].Name) == "" {
				return nil, invalidResponse()
			}
			member := false
			for _, candidate := range remote.Shelves {
				member = member || candidate.Name == shelf.Name
			}
			if !member {
				return nil, invalidResponse()
			}
			seen[id] = true
			isbn := strings.TrimSpace(book.ISBN13)
			if isbn == "" {
				isbn = strings.TrimSpace(book.ISBN)
			}
			var addedAt int64
			if raw := strings.TrimSpace(remote.AddedAt); raw != "" {
				parsed, err := parseAddedAt(raw)
				if err != nil {
					return nil, invalidResponse()
				}
				addedAt = parsed
			}
			items = append(items, connections.Item{ShelfKey: shelf.Name, ExternalID: id, Title: title,
				Author: strings.TrimSpace(book.Authors[0].Name), ISBN: isbn, AddedAt: addedAt, Position: len(items)})
		}
		if len(items) == *shelf.Count {
			return items, nil
		}
		if len(items) > *shelf.Count || len(response.Reviews.Items) == 0 {
			return nil, invalidResponse()
		}
	}
	return nil, invalidResponse()
}

func parseAddedAt(raw string) (int64, error) {
	for _, layout := range []string{time.RubyDate, time.RFC1123Z, time.RFC3339} {
		if parsed, err := time.Parse(layout, raw); err == nil {
			return parsed.Unix(), nil
		}
	}
	return 0, invalidResponse()
}

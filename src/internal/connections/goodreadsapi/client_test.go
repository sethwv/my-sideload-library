package goodreadsapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func response(body string) *http.Response {
	return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func testClient(fn roundTripFunc) *Client {
	client := New(fn)
	client.interval = 0
	return client
}

func shelvesXML(total int, entries ...string) string {
	return fmt.Sprintf(`<GoodreadsResponse><shelves total="%d">%s</shelves></GoodreadsResponse>`, total, strings.Join(entries, ""))
}

func shelfXML(name string, count int) string {
	return fmt.Sprintf(`<user_shelf><name>%s</name><book_count>%d</book_count></user_shelf>`, name, count)
}

func reviewsXML(shelf string, total, first, count int) string {
	var entries strings.Builder
	for id := first; id < first+count; id++ {
		fmt.Fprintf(&entries, `<review><book><id>%d</id><title>Book %d (Series, #1)</title><isbn13>9781234567890</isbn13><authors><author><name>Author</name></author></authors></book><date_added>Mon, 01 Jan 2024 00:00:00 +0000</date_added><shelves><shelf name="%s"/></shelves></review>`, id, id, shelf)
	}
	// The live API's end attribute does not reflect the requested page size.
	return fmt.Sprintf(`<GoodreadsResponse><shelf name="%s"/><reviews start="1" end="100" total="%d">%s</reviews></GoodreadsResponse>`, shelf, total, entries.String())
}

func TestNormalizeProfile(t *testing.T) {
	for _, input := range []string{"12345", " 12345 ", "https://www.goodreads.com/user/show/12345-reader", "https://goodreads.com/user/show/12345/"} {
		id, err := NormalizeProfile(input)
		if err != nil || id != "12345" {
			t.Errorf("NormalizeProfile(%q) = %q, %v", input, id, err)
		}
	}
	for _, input := range []string{
		"", "0", "-12345", "user12345", "https://evil.example/user/show/12345",
		"http://www.goodreads.com/user/show/12345", "https://www.goodreads.com:443/user/show/12345",
		"https://evil@www.goodreads.com/user/show/12345", "https://www.goodreads.com/author/show/12345",
		"https://www.goodreads.com/user/show/12345?x=1", "https://www.goodreads.com/user/show/12345#1",
		"https://www.goodreads.com/user/show/%31%32%33%34%35", "https://www.goodreads.com/user/show/12345/extra",
		"https://www.goodreads.com.evil.example/user/show/12345", "999999999999999999999999999999999",
	} {
		if _, err := NormalizeProfile(input); err == nil {
			t.Errorf("accepted invalid profile %q", input)
		}
	}
}

func TestDiscoverPaginationAndRequestConfiguration(t *testing.T) {
	calls := 0
	client := testClient(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.Scheme != "https" || req.URL.Host != "www.goodreads.com" || req.URL.Path != "/shelf/list.xml" {
			t.Fatal("unexpected API origin or path")
		}
		if req.Header.Get("User-Agent") != mobileUserAgent || !strings.HasPrefix(mobileUserAgent, "Dalvik/") {
			t.Fatal("mobile user agent missing")
		}
		if req.Header.Get("Authorization") != "" || req.URL.Query().Get("key") == "" || req.URL.Query().Get("user_id") != "12345" {
			t.Fatal("incorrect request access configuration")
		}
		if calls == 1 {
			var entries []string
			for i := 0; i < 100; i++ {
				entries = append(entries, shelfXML(fmt.Sprintf("shelf-%d", i), 0))
			}
			return response(shelvesXML(101, entries...)), nil
		}
		if req.URL.Query().Get("page") != "2" {
			t.Fatal("missing second page")
		}
		return response(shelvesXML(101, shelfXML("last", 0))), nil
	})
	shelves, err := client.Discover(context.Background(), "12345")
	if err != nil || len(shelves) != 101 || calls != 2 || shelves[100].Key != "last" {
		t.Fatalf("discovery: %d shelves, %d calls, %v", len(shelves), calls, err)
	}
}

func TestFetchCompletePaginationAndOverlappingShelves(t *testing.T) {
	calls := 0
	client := testClient(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.Path == "/shelf/list.xml" {
			return response(shelvesXML(3, shelfXML("read", 201), shelfXML("fiction", 1), shelfXML("empty", 0))), nil
		}
		shelf := req.URL.Query().Get("shelf")
		switch shelf {
		case "read":
			if req.URL.Query().Get("page") == "1" {
				return response(reviewsXML(shelf, 201, 1, 200)), nil
			}
			return response(reviewsXML(shelf, 201, 201, 1)), nil
		case "fiction":
			return response(reviewsXML(shelf, 1, 1, 1)), nil
		default:
			return response(reviewsXML(shelf, 0, 1, 0)), nil
		}
	})
	snapshot, err := client.Fetch(context.Background(), "12345", []string{"read", "fiction", "empty"})
	if err != nil || len(snapshot.Items) != 202 || len(snapshot.Shelves) != 3 || calls != 5 {
		t.Fatalf("fetch: %d items, %d shelves, %d calls, %v", len(snapshot.Items), len(snapshot.Shelves), calls, err)
	}
	book := snapshot.Items[0]
	if book.ExternalID != "1" || book.Author != "Author" || book.Title != "Book 1 (Series, #1)" ||
		book.ISBN != "9781234567890" || book.AddedAt != 1704067200 || book.Position != 0 || snapshot.Items[200].Position != 200 {
		t.Fatalf("incorrect normalization: %+v", book)
	}
	if snapshot.Items[201].ExternalID != "1" || snapshot.Items[201].ShelfKey != "fiction" {
		t.Fatal("book membership was incorrectly deduplicated across shelves")
	}
}

func TestAddedAtFormats(t *testing.T) {
	for _, raw := range []string{
		"Mon Jan 01 00:00:00 +0000 2024",
		"Mon, 01 Jan 2024 00:00:00 +0000",
		"2024-01-01T00:00:00Z",
	} {
		got, err := parseAddedAt(raw)
		if err != nil || got != 1704067200 {
			t.Errorf("parseAddedAt(%q) = %d, %v", raw, got, err)
		}
	}
}

func TestDiscoverRejectsIncompleteOrUnexpectedResponses(t *testing.T) {
	valid := shelvesXML(1, shelfXML("read", 1))
	for name, body := range map[string]string{
		"missing total":    strings.Replace(valid, ` total="1"`, "", 1),
		"negative total":   shelvesXML(-1),
		"too many shelves": shelvesXML(10001),
		"missing count":    `<GoodreadsResponse><shelves total="1"><user_shelf><name>read</name></user_shelf></shelves></GoodreadsResponse>`,
		"negative count":   shelvesXML(1, shelfXML("read", -1)),
		"duplicates":       shelvesXML(2, shelfXML("read", 1), shelfXML("read", 1)),
		"over total":       shelvesXML(0, shelfXML("read", 1)),
		"empty name":       shelvesXML(1, shelfXML("", 1)),
		"wrong account":    strings.Replace(valid, "<GoodreadsResponse>", "<GoodreadsResponse><user><id>999</id></user>", 1),
		"error envelope":   strings.Replace(valid, "<GoodreadsResponse>", "<GoodreadsResponse><error>private</error>", 1),
		"HTML":             "<html><body>sign in</body></html>",
		"wrong envelope":   "<response/>",
		"no shelves":       "<GoodreadsResponse/>",
		"malformed":        "<GoodreadsResponse",
		"empty":            "",
		"two documents":    valid + valid,
		"garbage suffix":   valid + "garbage",
		"oversized":        strings.Repeat("x", maxResponseSize+1),
	} {
		t.Run(name, func(t *testing.T) {
			client := testClient(func(*http.Request) (*http.Response, error) { return response(body), nil })
			got, err := client.Discover(context.Background(), "12345")
			if err == nil || len(got) != 0 {
				t.Fatalf("accepted invalid response: %d shelves, %v", len(got), err)
			}
		})
	}
}

func TestDiscoverRejectsRepeatedPagesAndChangingTotals(t *testing.T) {
	for _, changing := range []bool{false, true} {
		t.Run(strconv.FormatBool(changing), func(t *testing.T) {
			calls := 0
			client := testClient(func(*http.Request) (*http.Response, error) {
				calls++
				total := 2
				if changing && calls > 1 {
					total = 3
				}
				return response(shelvesXML(total, shelfXML("read", 0))), nil
			})
			got, err := client.Discover(context.Background(), "12345")
			if err == nil || len(got) != 0 || calls != 2 {
				t.Fatalf("accepted incomplete discovery: %d shelves, %d calls, %v", len(got), calls, err)
			}
		})
	}
}

func TestFetchRejectsIncompleteOrWrongShelfWithoutPartialSnapshot(t *testing.T) {
	valid := reviewsXML("read", 1, 1, 1)
	for name, body := range map[string]string{
		"wrong shelf":      reviewsXML("to-read", 1, 1, 1),
		"missing shelf":    strings.Replace(valid, `<shelf name="read"/>`, "", 1),
		"wrong membership": strings.Replace(valid, `<shelves><shelf name="read"/></shelves>`, `<shelves><shelf name="to-read"/></shelves>`, 1),
		"missing total":    strings.Replace(valid, ` total="1"`, "", 1),
		"changed total":    reviewsXML("read", 2, 1, 1),
		"missing book id":  strings.Replace(valid, "<id>1</id>", "", 1),
		"invalid book id":  strings.Replace(valid, "<id>1</id>", "<id>work:1</id>", 1),
		"empty title":      strings.Replace(valid, "Book 1 (Series, #1)", "", 1),
		"empty author":     strings.Replace(valid, "<name>Author</name>", "<name/>", 1),
		"bad date":         strings.Replace(valid, "Mon, 01 Jan 2024 00:00:00 +0000", "yesterday", 1),
		"premature ending": reviewsXML("read", 1, 1, 0),
		"extra records":    reviewsXML("read", 1, 1, 2),
		"error":            `<GoodreadsResponse><error>failure</error></GoodreadsResponse>`,
	} {
		t.Run(name, func(t *testing.T) {
			client := testClient(func(req *http.Request) (*http.Response, error) {
				if req.URL.Path == "/shelf/list.xml" {
					return response(shelvesXML(1, shelfXML("read", 1))), nil
				}
				return response(body), nil
			})
			snapshot, err := client.Fetch(context.Background(), "12345", []string{"read"})
			if err == nil || len(snapshot.Items) != 0 || len(snapshot.Shelves) != 0 {
				t.Fatalf("returned applicable partial snapshot: %+v, %v", snapshot, err)
			}
		})
	}
}

func TestFetchRejectsFailedRepeatedOrTruncatedLaterPages(t *testing.T) {
	for _, failure := range []string{"network", "repeated", "empty", "changing-total"} {
		t.Run(failure, func(t *testing.T) {
			calls := 0
			client := testClient(func(req *http.Request) (*http.Response, error) {
				calls++
				if req.URL.Path == "/shelf/list.xml" {
					return response(shelvesXML(1, shelfXML("read", 201))), nil
				}
				if req.URL.Query().Get("page") == "1" {
					return response(reviewsXML("read", 201, 1, 200)), nil
				}
				switch failure {
				case "network":
					return nil, errors.New("remote failure containing sensitive request details")
				case "repeated":
					return response(reviewsXML("read", 201, 1, 200)), nil
				case "changing-total":
					return response(reviewsXML("read", 200, 201, 1)), nil
				default:
					return response(reviewsXML("read", 201, 201, 0)), nil
				}
			})
			snapshot, err := client.Fetch(context.Background(), "12345", []string{"read"})
			if err == nil || len(snapshot.Items) != 0 || len(snapshot.Shelves) != 0 || calls != 3 {
				t.Fatalf("partial import: %d items, %d calls, %v", len(snapshot.Items), calls, err)
			}
		})
	}
}

func TestFetchUnknownShelfNeverRequestsReviews(t *testing.T) {
	client := testClient(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/shelf/list.xml" {
			t.Fatal("review endpoint called for an unknown shelf")
		}
		return response(shelvesXML(1, shelfXML("read", 1))), nil
	})
	if _, err := client.Fetch(context.Background(), "12345", []string{"nonexistent"}); err == nil {
		t.Fatal("unknown shelf accepted")
	}
}

func TestHTTPFailuresAreSafeAndDoNotRetry(t *testing.T) {
	for _, status := range []int{202, 301, 401, 403, 404, 429, 500, 503} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			calls := 0
			client := testClient(func(*http.Request) (*http.Response, error) {
				calls++
				res := response("sensitive remote response")
				res.StatusCode = status
				res.Header.Set("Retry-After", "120")
				res.Header.Set("Location", "https://evil.example/")
				return res, nil
			})
			_, err := client.Discover(context.Background(), "12345")
			if err == nil || calls != 1 {
				t.Fatalf("status %d: calls %d, error %v", status, calls, err)
			}
			if strings.Contains(err.Error(), accessKey()) || strings.Contains(err.Error(), "sensitive") || strings.Contains(err.Error(), "evil.example") {
				t.Fatal("unsafe request information escaped")
			}
			if status == 429 && !strings.Contains(err.Error(), "120 seconds") {
				t.Error("missing bounded rate-limit wait hint")
			}
		})
	}
}

func TestCancellationDuringPagination(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	client := New(roundTripFunc(func(*http.Request) (*http.Response, error) {
		calls++
		cancel()
		return response(shelvesXML(2, shelfXML("read", 0))), nil
	}))
	_, err := client.Discover(ctx, "12345")
	if err == nil || calls != 1 {
		t.Fatalf("cancelled discovery continued: %d calls, %v", calls, err)
	}
}

func TestOperationByteBudget(t *testing.T) {
	client := testClient(func(*http.Request) (*http.Response, error) {
		return response(shelvesXML(0)), nil
	})
	s := session{client: client, ctx: context.Background(), bytesRead: maxImportBytes}
	var result shelfResponse
	if err := s.get("/shelf/list.xml", pageQuery(1, 100), &result); err == nil {
		t.Fatal("import byte budget ignored")
	}
}

func TestPaginationCapsRejectTruncatedImports(t *testing.T) {
	t.Run("shelf discovery", func(t *testing.T) {
		calls := 0
		client := testClient(func(*http.Request) (*http.Response, error) {
			calls++
			return response(shelvesXML(101, shelfXML(fmt.Sprintf("shelf-%d", calls), 0))), nil
		})
		got, err := client.Discover(context.Background(), "12345")
		if err == nil || len(got) != 0 || calls != maxPages {
			t.Fatalf("discovery page cap ignored: %d shelves, %d calls, %v", len(got), calls, err)
		}
	})
	t.Run("review pagination", func(t *testing.T) {
		calls := 0
		client := testClient(func(req *http.Request) (*http.Response, error) {
			if req.URL.Path == "/shelf/list.xml" {
				return response(shelvesXML(1, shelfXML("read", 101))), nil
			}
			calls++
			return response(reviewsXML("read", 101, calls, 1)), nil
		})
		got, err := client.Fetch(context.Background(), "12345", []string{"read"})
		if err == nil || len(got.Items) != 0 || len(got.Shelves) != 0 || calls != maxPages {
			t.Fatalf("review page cap ignored: %d items, %d calls, %v", len(got.Items), calls, err)
		}
	})
}

func TestLivePublicShelf(t *testing.T) {
	profile := os.Getenv("GOODREADS_LIVE_PROFILE")
	shelf := os.Getenv("GOODREADS_LIVE_SHELF")
	if profile == "" || shelf == "" {
		t.Skip("set an explicit public test profile and shelf to run the live smoke check")
	}
	ctx, cancel := context.WithTimeout(context.Background(), operationBudget)
	defer cancel()
	snapshot, err := New(nil).Fetch(ctx, profile, []string{shelf})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("validated %d public shelf identities and %d books", len(snapshot.Shelves), len(snapshot.Items))
}

package index

import (
	"database/sql/driver"

	"github.com/sethwv/my-sideload-library/internal/epub"
	modernc "modernc.org/sqlite"
)

// Derived values use the same pure normalization on reads and writes, including
// pre-existing rows. No reimport or alias-table synchronization is necessary.
func init() {
	modernc.MustRegisterDeterministicScalarFunction("library_language", 1,
		func(_ *modernc.FunctionContext, args []driver.Value) (driver.Value, error) {
			raw, _ := args[0].(string)
			return languageKey(raw), nil
		})
	modernc.MustRegisterDeterministicScalarFunction("library_sort_title", 1,
		func(_ *modernc.FunctionContext, args []driver.Value) (driver.Value, error) {
			title, _ := args[0].(string)
			return epub.SortTitle(title), nil
		})
	modernc.MustRegisterDeterministicScalarFunction("library_publication_date", 1,
		func(_ *modernc.FunctionContext, args []driver.Value) (driver.Value, error) {
			raw, _ := args[0].(string)
			return nullIfEmpty(epub.NormalizePublicationDate(raw)), nil
		})
	modernc.MustRegisterDeterministicScalarFunction("library_has_author", 2,
		func(_ *modernc.FunctionContext, args []driver.Value) (driver.Value, error) {
			raw, _ := args[0].(string)
			wanted, _ := args[1].(string)
			key := epub.AuthorKey(wanted)
			for _, name := range epub.CleanAuthorNames([]string{raw}) {
				if key != "" && epub.AuthorKey(name) == key {
					return int64(1), nil
				}
			}
			return int64(0), nil
		})
}

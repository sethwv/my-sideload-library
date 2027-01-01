# Library metadata and shelf recovery

## Before upgrading

Stop the application and back up its data directory, including `index.db`,
`users.db`, and any corresponding `-wal` and `-shm` files. Keep this backup until
you have checked the recovered shelves and metadata. No EPUB files are rewritten.

## Automatic repairs

The next startup applies these targeted repairs:

- Rejected Hardcover matches are archived and removed from the enrichment layer.
  The next scan restores the original EPUB metadata and cover before enrichment
  tries again with stricter matching checks. Healthy matches and manual edits are
  preserved.
- Original orphaned enrichment, shelf membership, and file-location rows are
  archived before removal from the active index. Shelf memberships are reattached
  only when a single current book has corroborating identity evidence. Ambiguous
  records remain archived rather than being guessed or discarded.
- Known publication-date placeholders are treated as missing. Valid timestamps
  normalize to calendar dates without changing partial dates into invented
  month/day values. Deliberate manual dates are retained.

The local `library_recovery` table retains the original row JSON, original book
ID, and recovered book ID where resolved. This archive is excluded from the debug
API because it can include fields excluded from ordinary diagnostics. Retain it
and the backup for any manual investigation of unresolved memberships.

Recovery also runs after successful scans, so previously unresolved memberships
can reconnect when a book reappears. Connected-shelf references are reconciled
through the background enrichment queue, including when integrations are disabled.

## Provider verification

With Hardcover enabled, the background queue checks stored provider IDs in
batches. A stored ID alone does not clear a prior `no_match`; a successful lookup
and plausible title are required. Chaptarr records without a stored ID can retry
using their repaired title and author. Chaptarr's title and series remain primary.

Transient failures use capped backoff and stop after five attempts. Missing or
unrelated IDs stop immediately. The existing retry controls for no-match/error
results reset these verification attempts without deleting healthy metadata.

Duplicate consolidation checks native EPUB ISBNs or verified provider identity
with title, author, and language corroboration. A provider's default physical-edition
ISBN alone is not enough. Different translations, collaborators, or ambiguous
records may correctly remain separate.

## After upgrading

1. Let the initial scan finish and check **Book Club** and connected shelves.
2. Let provider verification finish, then inspect the books previously identified
   as incorrect matches.
3. Check author browsing, title sorting, and publication dates.
4. Keep the recovery archive and backup if any memberships remain unresolved.

Do not reset the entire library or enrichment layer to apply these fixes. A broad
reset removes useful identity evidence and may discard deliberate metadata edits.

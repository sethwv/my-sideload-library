# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).
This project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- Added administrator controls to disable accounts and configurable access capabilities for individual users.
- Added admin-role-only user impersonation with a visible session banner, a return-to-admin action, and start/end audit logs.
- Added private, shared, and public shelves with member management, configurable creation limits, and administrator shelf management.
- Added quick Favourites, Recent, and full shelf-picker controls to book details, including shelf downloads in EPUB and KEPUB formats.
- Added self-service email settings.
- Added Goodreads connected shelves that import selected source shelves, retain source ordering, match local books, and enrich unmatched items with Hardcover metadata and cached covers.
- Added a Goodreads import mode selector with CSV as the default and an optional API (Experimental) mode, including daily refresh, hourly retries, and protection against incomplete updates.
- Added selected-shelf enrichment controls, retry actions, and queue status for connected shelves.
- Added personal Hardcover shelf connections with scheduled daily synchronization, on-demand sync, and per-account sync status.
- Added configurable structured logging, optional HTTP access records, and sensitive-data redaction.
- Added an opt-in, token-protected diagnostics listener for runtime status, task summaries, database schemas, and read-only queries that exclude sensitive data and tolerate transient database locks.

### Changed

- Consolidated password, digest, bookmark-link, and available email settings under the account pages.
- Made password reset available only when an administrator enables it after configuring SMTP and a public URL.
- Updated book cards with cover title overlays and abbreviated author names when space is limited.
- Renamed the administrator metadata page to Enrichment.
- Prioritized local-library enrichment over unmatched connected-shelf items, processed independent lookups concurrently, and batched known Hardcover IDs while respecting provider rate limits and retry delays.
- Made connected shelves read-only provider-managed views, with provider tabs and sync controls in account settings.
- Grouped user-management controls into account, permissions, and security sections, with role defaults shown for permission overrides.

### Security

- Revoked active sessions when an administrator disables an account and blocked disabled accounts from authentication flows.
- Added CSRF protection for authenticated state-changing requests.
- Rate-limited failed login attempts and password-reset requests.
- Hardened redirect handling and remote cover fetching.

### Fixed

- Preserved shelf memberships and connected-book links across library moves, archived orphaned records before recovery, and stopped incomplete scans from pruning the index.
- Rejected unrelated Hardcover results when EPUB authors are missing, including incorrectly matched multi-book sets, and rechecked previously rejected matches without overwriting Chaptarr or manual metadata.
- Sorted books by their displayed enriched titles, normalized placeholder publication dates, and grouped author initial variants consistently across browsing and filters.
- Restricted automatic duplicate consolidation to corroborated identities instead of shared provider-default ISBNs.
- Parsed Chaptarr series lists, ranges, and split-volume positions without mixing one series' name with another series' number, and added automatic repair for previously imported malformed values.
- Filled missing book authors from enrichment providers and repaired title text incorrectly stored as an author when a Chaptarr path match confirms the identity.
- Formatted slash-separated and space-separated EPUB publication dates consistently.
- Disabled email digest jobs while SMTP is unavailable and refreshed task availability when SMTP settings change.
- Restored Kobo quick shelf controls and shelf-selection icons, and prevented background search fields from receiving focus while a modal is open.
- Allowed session cookies over HTTP for trusted LAN deployments.
- Displayed background task failures in the administrator task list.
- Supported scoped Hardcover API keys and paginated Chaptarr catalog refreshes, including downloaded ebooks with monitoring disabled. Manual Chaptarr metadata checks now use the cached catalog without rebuilding it, and prior Chaptarr misses are reconciled after each refresh.
- Routed the administrator menu to the first page available to the signed-in user's permissions.

## [v0.0.3] - 2026-10-02

### Added

- Added a first-run setup flow for creating the initial administrator account.
- Added background task administration for library scans, scheduled email digests, and Chaptarr catalog refreshes.
- Added configurable KEPUB downloads, including an option to write enriched series metadata for Kobo NickelSeries imports.
- Added standalone macOS downloads for Apple Silicon and Intel Macs.
- Added command-line user administration, including a break-glass password reset command.
- Added an application favicon.

### Changed

- Renamed the project to my-sideload-library and updated its application, container, and release identities.
- Reorganized administrator configuration into dedicated server, email, and integration pages.
- Cached Chaptarr catalogs locally and refresh them on a schedule before using Hardcover fallback matches.
- Generated and persisted a session secret when none is configured, while retaining support for an environment override.
- Linked the footer's build version directly to its source tag or commit.

### Fixed

- Made the server available while the initial library scan runs in the background.

## [v0.0.2] - 2026-09-16

### Fixed

- Made duplicate-book consolidation and canonical-record promotion atomic to prevent interrupted scans from leaving inconsistent library data.
- Made automatic enrichment and manual metadata writes atomic so related fields cannot be left partially updated after a failure.

### Security

- Hardened redirects, sessions, SMTP delivery, and remote cover fetching.
- Replaced a vulnerable image-processing dependency.

## [v0.0.1] - 2026-09-15
*(Initial Release, Not Exhaustive)*

### Added

- Added a self-hosted EPUB library with indexing, browsing, search, EPUB downloads, and on-demand KEPUB conversion.
- Added author and series browsing, release-date sorting, book details, and shareable book links.
- Added per-user shelves, favorites, and configurable appearance modes.
- Added multi-user accounts, role-based administration, invitations, password resets, and bookmarkable e-reader login links.
- Added optional Hardcover and Chaptarr metadata enrichment, including cover replacement and manual metadata editing.
- Added Docker images and standalone Windows and Debian binary releases.
- Added duplicate-book consolidation with multiple file locations and filters for books without provider matches.
- Added light, dark, and system appearance modes.
- Added individual author links and browsing for books with multiple authors.

### Changed

- Allowed multiple library directories to be indexed as one library.
- Improved navigation, pagination, and touch-friendly layouts for Kobo e-reader browsers.

### Fixed

- Improved modal behavior, toolbar layout, and card rendering on Kobo browsers.
- Made metadata enrichment precedence deterministic and improved chained Chaptarr and Hardcover matching.
- Accepted EPUB package documents mislabeled as XML 1.1.

### Security

- Restricted bookmarkable login sessions to library viewing and shelves.
- Required an explicit public URL before sending password reset and invitation emails.

---
title: Goodreads Imports
parent: User Guide
nav_order: 5.1
---

# Goodreads Imports

Open **Account → Connections → Goodreads** to import reading lists as connected shelves.

| Mode | What you provide | How updates happen |
| --- | --- | --- |
| **CSV** (default) | A Goodreads Library Export CSV | Upload a new export when you want to update your books. |
| **API (Experimental)** | Your Goodreads user ID or profile URL, with public shelves | Sync selected shelves manually, then refresh automatically each day. |

Connected shelves are managed by the import. Change their contents in Goodreads, then update the import rather than editing the connected shelf locally.

Books are matched to your local library when possible. Books without a local match can appear as missing items. Importing Goodreads shelves does not download EPUB files.

## Import a CSV

CSV is selected by default for new and existing accounts. Use it if you want to keep your Goodreads shelves private or prefer manual updates.

1. Open [Goodreads Library Export](https://www.goodreads.com/review/import) and download your library export.
2. In the Goodreads connection page, leave **Import mode** set to **CSV**. If you changed it previously, select **CSV** and choose **Set mode**.
3. Choose the exported CSV file, which must be smaller than 10 MB, then select **Import Goodreads CSV**.
4. Under **Sync these shelves**, select the shelves you want in your library.
5. Select **Sync** to apply that selection.

To refresh the books later, export your Goodreads library again and upload it using **Update Goodreads CSV**. Existing shelf selections are retained when those shelves are still present in the export.

The **Sync** button applies your shelf selection to the uploaded data. It does not fetch a newer export for you. CSV mode has no automatic refresh.

## Use API (Experimental)

This mode is unofficial, supports public shelves only, and may stop working. Only use it if you are comfortable with the selected shelves being public. CSV remains available if you need private shelves or the connection is unavailable.

1. Set **Import mode** to **API (Experimental)** and select **Set mode**.
2. Enter your numeric Goodreads user ID or your full HTTPS profile URL, such as `https://www.goodreads.com/user/show/12345678`.
3. Select **Discover shelves**.
4. Under **Sync these public shelves**, select the shelves you want to import.
5. Select **Sync Goodreads shelves**.

Discovering shelves alone does not import books. After a successful sync, your profile and selected shelves are saved.

### Refresh timing

- Selected shelves refresh automatically every 24 hours after a successful sync.
- A failed refresh is retried after one hour. Your last complete import remains available if Goodreads cannot be reached or returns incomplete data.
- Refresh timing survives server restarts.
- Use **Sync Goodreads shelves** whenever you want to refresh immediately or apply a new selection.
- No automatic refresh runs when no shelves are selected.

Administrators can inspect the Goodreads refresh task under **Admin → Tasks**.

## Change modes or profiles

Changing **Import mode** and selecting **Set mode** does not change your imported books or connected shelves. A successful import or sync updates them; books absent from the refreshed source shelf can be removed from that connected shelf.

Switching to **CSV** stops automatic Goodreads refreshes. Switching back to **API (Experimental)** resumes automatic refresh for a previously synced profile with selected shelves. If you uploaded a CSV in between, set up and sync your profile again.

To use a different Goodreads profile, enter its ID or URL and discover its shelves. If you already have an imported library, confirm replacement before syncing. A successful replacement uses the new profile's selected shelves rather than combining two profiles' libraries.

## Troubleshooting

| Problem | What to try |
| --- | --- |
| Profile is rejected | Use the numeric user ID from your Goodreads profile, or its full HTTPS profile URL. A book or author URL is not a user profile. |
| Shelves cannot be discovered | Check the profile and shelf visibility. Retry later or use CSV. |
| A selected shelf is no longer available | Discover shelves again, update your selection, and sync. |
| Refresh fails or data is incomplete | Keep using the last complete import. Retry later, or switch to CSV and upload a fresh export. |
| Goodreads asks you to wait | Wait for the indicated time before retrying. Automatic refresh failures retry after an hour. |
| Books appear as missing | Those books have not been matched to EPUBs in the local library. Importing a shelf does not add the files. |
| CSV books look out of date | Upload a fresh Goodreads export. Selecting **Sync** alone only reapplies the uploaded data. |

## Remove Goodreads

Select **Remove Goodreads** and confirm to disconnect and remove its connected shelves. This stops automatic refreshes. It does not delete the library's EPUB files.

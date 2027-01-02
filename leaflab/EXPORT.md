# Exporting Readings from LeafLab

Download full, unsummarised readings over HTTPS for use in Jupyter, pandas, polars, or other notebook workflows.

## 1. Create and Revoke a Notebook Credential

Notebook exports authenticate with a dedicated bearer token created in `leaflab-ui`:

1. Sign in to `leaflab-ui` and open **`/notebooks`**.
2. Create a new **notebook** credential (give it a descriptive label).
3. Copy the token immediately — it is shown once and stored only as a SHA-256 hash.
4. To revoke a credential, open **`/notebooks`** and click **Revoke** next to that credential. Revocation takes effect immediately.

## 2. Download an Export (CSV or Parquet)

Send an authenticated `GET` request to **`/api/v1/export`** on your `leaflab-ui` host with the token in the `Authorization` header:

```bash
curl --fail-with-body -sS \
  -H "Authorization: Bearer $LEAFLAB_TOKEN" \
  "https://<leaflab-ui-host>/api/v1/export?format=parquet&period=last_7d&region_id=4" \
  -o readings.parquet
```

For CSV:

```bash
curl --fail-with-body -sS \
  -H "Authorization: Bearer $LEAFLAB_TOKEN" \
  "https://<leaflab-ui-host>/api/v1/export?format=csv&from=2026-12-01T00:00:00Z&to=2026-12-08T00:00:00Z&sensor_id=12" \
  -o readings.csv
```

The export covers only what the credential's owner currently owns. Its history may start at the start of that ownership.

> **Header-only auth:** Always pass the credential via `Authorization: Bearer <token>`. Tokens in URL query parameters are rejected so credentials do not leak into access logs or browser history.

## 3. Load Directly in a Notebook

One-line reads with no post-processing cleanup:

```python
# pandas — Parquet
import pandas as pd
df = pd.read_parquet("readings.parquet")

# pandas — CSV
df = pd.read_csv("readings.csv")

# polars — Parquet
import polars as pl
df = pl.read_parquet("readings.parquet")

# polars — CSV
df = pl.read_csv("readings.csv")
```

Parquet exports preserve column types (timestamps, numbers, booleans, and text). Both formats contain the same columns and values.

## 4. Query Parameters & Invalid Readings

An export accepts the same filters, time ranges, named periods, and time zones as LeafLab's reading queries:

- **`format`** (required): `csv` or `parquet`.
- **Time range** (required): either an explicit `from` / `to` instant range (RFC 3339 timestamps) or a named `period` (e.g. `last_24h`, `last_7d`, `last_30d`, `yesterday`, `today`).
- **`tz`** (optional): IANA time zone (e.g. `America/New_York`, `UTC`) used to resolve named periods and reported in the response.
- **Filters** (optional): `region_id`, `board_id`, `sensor_id`, `sensor_type`.
- **`include-shared`** (optional): `true` also covers what others shared with you: friend board shares (view-only), and household board shares (view-only or help-run) and household location shares (view-only). Default `false` covers only what you own, unless a filter names a shared `board_id`, `sensor_id` or `region_id`.

A request with no time range, an unrecognised filter, or an unsupported format is refused and returns no file.

### Whose readings you get

An export covers your own data by default, and shared content only when you ask for it, the same as the web UI:

- **Own data only by default.** An export without `include-shared=true` covers only the boards and locations you own. Naming a shared `board_id` or `sensor_id` brings that one board (or sensor's board) in. Naming a `sensor_id`, `board_id`, `region_id`, or `sensor_type` that belongs to another user, or that you cannot see, gets the same not-found answer as an id that does not exist (`404`). Admin role does not change this.
- **When shared content was left out, the response says so.** If you have shared content matching the filters but it was not included, the response carries the header `X-Export-Shared-Left-Out: true`. Pass `include-shared=true` to include it.
- **Every row names its owner.** `owner_display_name` names the board's owner for every row, including rows from shared boards.
- **Shared boards are limited as in the web UI.** A view-only friend grant gives readings only from when the share began (or the board's history start, whichever the share allows), and no location columns: `location_path` is empty for friend-shared rows. A household board share is covered as in the web UI, and a location a board sits in is named only when that location is also shared with the household.
- **Household location shares add only the owner's readings taken there.** An export covers the shared location, the owner's locations beneath it, and the owner's sensors currently placed in them, for readings recorded in a location while it was inside the shared one.
- **Ended access stops an export visibly.** Once a share ends (withdrawn, left, removed, dissolved or ownership changed), the next request gets `404` as for an id that does not exist, and an export already streaming fails with `permission_denied` saying access to exported content ended. Rejoining does not revive the old grant.
- **From the start of your ownership.** A board you took over gives you readings from the moment you became its owner. Readings from earlier owners are not included (their rows are left out, not blanked), and retired sensors that were retired before you took over are hidden.
- **Blank location columns for others' locations.** A reading placed in a location another user owns keeps its row and every column, but `location_path` and `owner_display_name` are empty.
- A board with no owner, or a caller with no LeafLab account, exports a header-only file.

### When access ends during a download

A download whose access ends before it starts fails with an error status (`403`). If access ends while the file is streaming, the transfer is visibly aborted instead of ending as a clean, short file.

### Invalid readings

Unlike charts and summary queries, exports include readings marked invalid. Each row includes an invalid-reading boolean column so you can filter them out (`df[~df["is_invalid"]]` in pandas or `df.filter(~pl.col("is_invalid"))` in polars) to reproduce LeafLab's reported figures.

### Snapshot semantics

When a range ends at `now` or in the future, the export fixes its upper bound when it starts so readings arriving during the download are excluded. The response states the effective start, end, and time zone used.

## 5. Finding IDs

| Identifier | Where to find it |
| --- | --- |
| **Location (`region_id`)** | Open **Regions** (`/regions`) and select a location; the ID is in the URL `/regions/{region_id}`. |
| **Board (`board_id`)** | Open **Boards** (`/boards`) and select a board; the ID is in the URL `/boards/{board_id}`. |
| **Sensor (`sensor_id`)** | Open a board page (`/boards/{board_id}`) and click a sensor's history link; the ID is in the URL `/sensors/{sensor_id}/history`. |
| **Sensor type (`sensor_type`)** | Before the sensor-type dashboard page exists (M9+), sensor type names are listed in the sensor type picker (`/dashboards/types`, URL `/dashboards/types/{sensor_type}`) and on each sensor row of `/boards/{board_id}`. Pass the sensor type name string (not a numeric ID). |

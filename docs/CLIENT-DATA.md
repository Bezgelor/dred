# Client Data releases

Choose **Client Data** when creating a project. DRED identifies the subtype from the upload. Both types require staff review and a signed release.

## Language Pack

DRED 0.2.8 supports translations of the English text in WildStar build 16042. Set the game language to English. One language pack can be installed alongside table patches. Remove the current pack before installing a different one.

Upload a UTF-8 JSON dictionary or a single gzip-compressed dictionary with the extension `.dat`. For example, a partial dictionary might contain `{"123":"Hola, $(player.name)!"}`. Use actual text IDs from the English client and keep the original placeholders. Only upload text you have permission to distribute. Keep installers, game archives and original text files out of the upload. The limit is 16 MiB uploaded, 48 MiB for the expanded manifest and 64 KiB per string.

DRED packages the dictionary as format 3. The desktop verifies the signed package and the local English archive layout before writing anything. It refuses unknown IDs. Untranslated lines and lines with mismatched formatting tokens keep their English text. My Addons shows the number skipped for formatting. Disable restores the original text. Remove also deletes the saved package. Close WildStar and the launcher first.

## Table Patch

Use `dred-tbl` to compare two extracted WildStar build 16042 tables. It runs
locally on Windows, Linux and macOS. Only the JSON patch belongs on DRED.

## Create the patch

1. Keep an untouched copy of the original table from the game's `DB` directory.
   Edit a second copy with a TBL editor that rebuilds the ID lookup. Both files
   must have the same internal name and columns. Their filenames can differ.
2. From the DRED source tree, build the tool once.

   ```sh
   cd app
   cargo build --locked --release -p dred-core --bin dred-tbl
   ```

3. Run the program in `target/release`. On Windows, use
   `.\dred-tbl.exe` in PowerShell. On Linux and macOS, use `./dred-tbl`.
   The following examples assume the program is on your PATH.

   ```sh
   dred-tbl Original.tbl Edited.tbl patch.json
   dred-tbl --preview Original.tbl patch.json Preview.tbl
   ```

   The first command compares rows by ID. It applies the patch in memory and
   checks every resulting field against the edited file. The optional second
   command writes a detached table for inspection. Both commands require a
   new output filename. Neither opens the game installation. Row order, string
   storage and padding can differ between equivalent tables.

4. Read the patch. Check the table, IDs, fields and values. Any new text you
   put in a field will be visible in the patch. Keep the source tables and
   preview private.
5. Choose **New Project → Client Data** on the website. Explain what players
   will see, which servers support the change and what happens if they turn
   it off. Upload `patch.json`, choose a version and channel, and submit it
   for review. Every release needs staff approval and a signature.

## Format 2

This example uses a fictional table. The generator also includes `sha256`,
the digest of the original, uncompressed file. Keep that value so DRED can
refuse the patch if a player's table differs.

```json
{
  "format": 2,
  "build": 16042,
  "table": "Colors.tbl",
  "changes": [
    {"operation": "update", "id": 1, "set": {"red": 120}},
    {"operation": "clone", "source": 1, "id": 5, "set": {"red": 101}},
    {"operation": "add", "id": 6, "set": {"red": 200}},
    {"operation": "delete", "id": 3}
  ]
}
```

| Operation | Rule |
| --- | --- |
| `update` | Set the named fields of an existing row. |
| `clone` | Copy a row from the original table into a new ID, then apply any overrides. |
| `add` | Supply every field except the ID for a new row. |
| `delete` | Remove an existing row. Other tables may still reference it. |

A clone always reads the original row, even if this patch or another mod
changes that row. The generator prefers clones to keep new rows compact.
The ID is the row key and cannot appear in `set`. Each patch can target a row
only once. Field names are case sensitive.

The website checks the operation, identifier and scalar value syntax. DRED
checks the table, rows and actual column types on the player's machine. Use
JSON numbers for unsigned 32-bit and 64-bit integers and finite 32-bit
floats, true or false for booleans, and text for string columns. Use an
integer-preserving editor for large numbers. A valid patch may still
break gameplay. Test on a disposable installation and a compatible server.

## Limits and recovery

DRED reads the directory locations from `ClientData.archive`. Two build
16042 installations can have different archive sizes and still work. DRED
checks both indexes, the list of packed file hashes and lengths, the space
reserved for each directory, and the actual contents of each table it will
change. If the archive reports free space, DRED checks that the gaps between
allocations have matching free-block tags and total exactly the declared
number of bytes. It leaves those blocks untouched and appends new data.
It also checks any existing backup before writing. If verification
fails, leave the files and backups in place. Never trim or pad an archive
to make its size match another installation.

- One populated build 16042 DB table per project. Use the exact internal
  name followed by `.tbl`. The table name can contain letters, digits and
  underscores. No paths, raw offsets or scripts. Empty tables and tables
  whose filenames differ from their internal names are unsupported.
- Up to 64 changes in 16 KiB of JSON. IDs are below 2,000,000. A changed
  string is limited to 256 UTF-8 bytes and cannot contain control characters.
  Each uncompressed table must fit in 64 MiB. The combined archive additions
  and the original table backups each have a 128 MiB limit.
- Character creation has extra rules because IDs can refer to saved
  characters. Clone a stock template, change only `raceId` and use IDs
  700–763. Keep earlier mappings in updates. Format 1 recipes still work.
- Install up to 16 projects per game folder. Different projects can change
  different rows of the same table. For two changes to the same row, DRED
  names the conflicting projects before it writes. Disable one to use the other.
- Close WildStar and its launcher before changing Client Data. DRED keeps
  a shared backup under `Patch` and rebuilds the enabled set from stock.
  Disabling the last active mod restores the original files. Removing the
  last installed mod also removes the backup. **Restore original** after
  an interrupted change disables all mods. These operations work offline.
- If you used the earlier development build with a single-project backup,
  remove that test mod with the earlier build before switching. Never
  delete a backup by hand.

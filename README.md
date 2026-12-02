# ncp-object-storage-terminal

A small interactive terminal for uploading large batches of files to
[NAVER Cloud Object Storage](https://www.ncloud.com/product/storage/objectStorage)
(S3-compatible) with several goroutine workers, and for checking what landed.

It is meant for large batches of PDF and XML documents. A long upload that
stops halfway should not have to start over, so a run can resume from a given
file.

## Features

- Browse local folders with `ls` and `cd`, then upload every PDF/XML file in
  the current folder to the selected bucket and prefix
- Parallel uploads: `workers N` sets the number of goroutines
- Live progress per worker; failed files are logged and counted, and the run
  keeps going instead of stopping at the first error
- Resume: `breakpoint N` skips the first N files of the folder
- `list bucket` shows up to 1,000 objects; `count bucket` pages through all of
  them and shows the latest key
- Correct `Content-Type` for `.pdf` and `.xml` (case-insensitive)
- Runs on Windows, macOS and Linux

## Setup

```bash
export NCP_ACCESS_KEY=...
export NCP_SECRET_KEY=...
# optional
export NCP_ENDPOINT=https://kr.object.ncloudstorage.com   # default
export NCP_REGION=kr-standard                             # default

go run .
```

The keys can also be baked into a private build:

```bash
go build -ldflags "-X github.com/freeKrpark/ncp-object-storage-terminal/client.accessKey=... \
  -X github.com/freeKrpark/ncp-object-storage-terminal/client.secretKey=..."
```

## Commands

| Command | What it does |
|---|---|
| `ls` | List the current local folder |
| `cd <dir>` | Change the local folder |
| `show buckets` | List buckets |
| `use <bucket>` | Select a bucket |
| `set <prefix>` | Set the folder (prefix) inside the bucket |
| `workers <n>` | Number of upload goroutines (1 or more) |
| `breakpoint <n>` | Skip the first n PDF/XML files, to resume a run |
| `start upload` | Upload the PDF/XML files in the current folder |
| `list bucket` | List up to 1,000 objects under the prefix |
| `count bucket` | Count every object under the prefix |
| `help` | Show the commands |
| `q`, `exit` | Quit |

Example:

```text
$ cd D:\export\2025-01
$ use documents
$ set raw/2025-01
$ workers 8
$ start upload
Files to upload: 12840
Uploading... / 3120/12840
Worker#0: 391 uploaded, now 1020250012345.pdf
...
```

## Design notes

- **Workers and a channel.** File names go into an unbuffered channel and N
  workers pull from it, so memory stays flat however many files there are.
- **No shared counters without synchronisation.** Upload counts are
  `atomic.Int64` and the "current file" per worker is guarded by a mutex, so
  the progress goroutine can read them while workers write (`go test -race`
  passes).
- **The progress goroutine stops cleanly** through a `stop` channel once the
  workers finish, instead of being left running on a stopped ticker.
- **The S3 client sits behind a small interface**, so the upload logic is
  tested with a fake: worker counts, resume, failure counting and content
  types are covered without a network.

## Tests

```bash
go test -race ./...
```
- **[ncp-object-storage-terminal](https://github.com/freeKrpark/ncp-object-storage-terminal)** — 워커 고루틴으로 대량 파일을 병렬 업로드하는 NCP Object Storage 대화형 터미널

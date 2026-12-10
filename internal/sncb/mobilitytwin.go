package sncb

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"runtime"
	"strings"
	"unicode"
)

// MobilityTwin.Brussels (a research project of the CoDE lab, ULB) keeps a daily copy of Infrabel's D-1
// punctuality data, so a day Infrabel's D-1 dataset no longer holds and whose month is not published yet
// can still be ingested. A file holds the day its rows' datdep names and is stored at 06:00 UTC the next
// day: for day D, any timestamp on D+1 after 06:00 UTC returns it. A missing day (an outage) returns an
// earlier file or an empty array, so every row's datdep is checked. The response is a JSON array of
// objects with the D-1 CSV's lowercase columns (d1Columns), null for empty; a full day is about 40 MB.
const (
	mobilityTwinDataset = "mobilitytwin-infrabel-punctuality"
	mobilityTwinBase    = "https://api.mobilitytwin.brussels/infrabel/punctuality"
	mobilityTwinSignup  = "https://mobilitytwin.brussels/auth/register/"
)

var mobilityTwinAttribution = Attribution{
	"MobilityTwin.Brussels (https://mobilitytwin.brussels), a research project of the CoDE lab, ULB: its daily copy of Infrabel's D-1 punctuality data. Cite: Gaspard Merten and Mahmoud Sakr, \"Brussels Mobility Twin (Data and Resources Paper)\", ACM SIGSPATIAL '23, doi:10.1145/3589132.3625634",
	"Underlying data: Infrabel open data (https://opendata.infrabel.be), CC0 1.0 (https://creativecommons.org/publicdomain/zero/1.0/); data: Infrabel open data",
}

// attributionOf credits the source a stored day came from.
func attributionOf(dataset string) Attribution {
	if dataset == mobilityTwinDataset {
		return mobilityTwinAttribution
	}
	return infrabelAttribution
}

// mobilityTwinURL asks for the file stored the day after date, at noon UTC, well after its 06:00 UTC store.
func mobilityTwinURL(date string) string {
	return mobilityTwinBase + "?timestamp=" + addDays(date, 1) + "T12:00:00Z"
}

// mobilityTwinHasDay refuses a date whose file MobilityTwin cannot hold yet (stored 06:00 UTC the next day).
func mobilityTwinHasDay(date string, nowMs int64) error {
	next := addDays(date, 1)
	if utcISO(nowMs) < next+"T06:00:00.000Z" { // utcISO's format, so the strings compare as times
		return usageError("ingest --date %s: MobilityTwin stores that day at 06:00 UTC on %s; pass an earlier date, or for yesterday use --yesterday", date, next)
	}
	return nil
}

// readToken reads a MobilityTwin token from path. Errors name the path, never the content.
func readToken(path string) (string, error) {
	howTo := fmt.Sprintf("register for a free account at %s, generate a token on your account page, and save it in %s with mode 600 (chmod 600 %s), or pass --token-file PATH", mobilityTwinSignup, path, path)
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", cliError("token_missing", "no MobilityTwin token at "+path+": "+howTo)
	}
	if err != nil {
		return "", cliError("token_error", fmt.Sprintf("cannot read the MobilityTwin token file (%s)", fsMessage(err, "stat", path)))
	}
	if !info.Mode().IsRegular() {
		return "", cliError("token_error", path+" is not a file: "+howTo)
	}
	// Windows has no group/other mode bits; the file inherits its folder's permissions there.
	if perm := info.Mode().Perm(); runtime.GOOS != "windows" && perm&0o077 != 0 {
		return "", cliError("token_insecure", fmt.Sprintf("the MobilityTwin token file %s is open to other users (mode %04o); run chmod 600 %s", path, perm, path))
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", cliError("token_error", fmt.Sprintf("cannot read the MobilityTwin token file (%s)", fsMessage(err, "open", path)))
	}
	token := strings.TrimSpace(string(b))
	if token == "" {
		return "", cliError("token_missing", path+" is empty: "+howTo)
	}
	if strings.ContainsFunc(token, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return "", cliError("token_error", path+" holds more than one token: keep only the token on one line")
	}
	return token, nil
}

// mobilityTwinRecords stream-decodes the response array into D-1 CSV records in d1Columns order, one
// object at a time, so the 40 MB day never sits in memory as a document.
func mobilityTwinRecords(r io.Reader, where string) recordStream {
	dec := json.NewDecoder(bufio.NewReaderSize(r, 1<<20))
	dec.UseNumber()
	notRows := func() error {
		return cliError("invalid_data", fmt.Sprintf("%s: not a MobilityTwin punctuality response (expected a JSON array of rows, at byte %d)", where, dec.InputOffset()))
	}
	started := false
	return func() ([]string, bool, error) {
		if !started {
			started = true
			if t, err := dec.Token(); err != nil || t != json.Delim('[') {
				return nil, false, notRows()
			}
		}
		if !dec.More() {
			if t, err := dec.Token(); err != nil || t != json.Delim(']') {
				return nil, false, notRows()
			}
			return nil, false, nil
		}
		var obj map[string]any
		if err := dec.Decode(&obj); err != nil {
			return nil, false, notRows()
		}
		fields := make([]string, len(d1Columns))
		for i, c := range d1Columns {
			switch v := obj[c].(type) {
			case nil:
			case string:
				fields[i] = v
			case json.Number:
				fields[i] = v.String()
			default:
				return nil, false, cliError("invalid_data", fmt.Sprintf("%s: field %s is neither a string, a number nor null", where, c))
			}
		}
		return fields, true, nil
	}
}

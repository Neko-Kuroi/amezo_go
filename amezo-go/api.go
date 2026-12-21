package main

// api.go - 読み取り専用 JSON API と全体用 RSS (Python 版 api.py / amezo.py の API・RSS 部)
//
//	GET /api.cgi?boards
//	GET /api.cgi?board=main[&limit=50][&archived=1]
//	GET /api.cgi?board=main&thread=261220204922[&since=50]
//
// 保存形式は変えない。非表示スレッド・秘密鍵・keys.txt・delpass.txt は出さない。
// 鍵つきスレッドは題名とレス数だけ出し、本文は出さない (403)。

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	rssNewFile     = "rss.xml"
	rssUpdatesFile = "updates.xml"
	rssMaxItems    = 50
	apiListMax     = 200
)

var resLineRe = regexp.MustCompile(
	`<dl><dt>(\d+)(?:<font size=\+2[^>]*>.*?</font>)?投稿者：` +
		`<font color=forestgreen><b>(.*?) </b></font>` +
		`<font size=-1 class="meta" data-id="([^"]*)"(?: data-trip="([^"]*)")?>` +
		`　投稿日：([^<]*?) ID:([^<]*?)</font><br><dd>(.*?) </dl>`)
var resDateRe = regexp.MustCompile(`(\d{4})年(\d{2})月(\d{2})日\(.\)(\d{2})時(\d{2})分(\d{2})秒`)
var brTagRe = regexp.MustCompile(`<br\s*/?>`)

func plainText(htmlText string) string {
	s := brTagRe.ReplaceAllString(htmlText, "\n")
	s = stripTags(s)
	return htmlUnescape(s)
}

type apiPost struct {
	Num      int     `json:"num"`
	Name     string  `json:"name"`
	Trip     *string `json:"trip"`
	Cap      bool    `json:"cap"`
	ID       *string `json:"id"`
	Date     string  `json:"date"`
	DateISO  *string `json:"date_iso"`
	BodyHTML string  `json:"body_html"`
	BodyText string  `json:"body_text"`
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func parseResLine(line string) *apiPost {
	m := resLineRe.FindStringSubmatch(line)
	if m == nil {
		return nil
	}
	num, _ := strconv.Atoi(m[1])
	name := strings.TrimSpace(plainText(m[2]))
	capMarkFound := strings.HasSuffix(name, capMark)
	if capMarkFound {
		name = name[:len(name)-len(capMark)]
	}
	trip := m[4]
	if i := strings.Index(name, tripMark); i >= 0 {
		if trip == "" {
			trip = name[i+len(tripMark):]
		}
		name = name[:i]
	}
	var dateISO *string
	if dm := resDateRe.FindStringSubmatch(m[5]); dm != nil {
		nums := make([]int, 6)
		for i := 0; i < 6; i++ {
			nums[i], _ = strconv.Atoi(dm[i+1])
		}
		epoch := jstToEpoch(nums[0], nums[1], nums[2], nums[3], nums[4], nums[5])
		s := time.Unix(epoch, 0).In(time.FixedZone("JST", 9*3600)).Format("2006-01-02T15:04:05+09:00")
		dateISO = &s
	}
	id := m[6]
	if id == "" {
		id = m[3]
	}
	return &apiPost{
		Num: num, Name: name, Trip: strPtr(trip), Cap: capMarkFound,
		ID: strPtr(id), Date: m[5], DateISO: dateISO,
		BodyHTML: m[7], BodyText: plainText(m[7]),
	}
}

type apiBoard struct {
	Folder  string `json:"folder"`
	Color   string `json:"color"`
	Title   string `json:"title"`
	Threads *int   `json:"threads,omitempty"`
}

func boardsList() []apiBoard {
	var boards []apiBoard
	for _, line := range blistLines() {
		if line == "" {
			continue
		}
		parts := splitString(line, ',')
		folder := parts[0]
		if folder == "" {
			continue
		}
		color, title := "", folder
		if len(parts) > 1 {
			color = strings.TrimSuffix(splitString(parts[1], '!')[0], "*")
		}
		if len(parts) > 2 {
			title = strings.ReplaceAll(parts[2], "#c#", ",")
			if i := strings.Index(title, `alt="`); i >= 0 {
				rest := title[i+5:]
				if j := strings.IndexByte(rest, '"'); j >= 0 {
					title = rest[:j]
				}
			} else {
				title = strings.TrimSpace(plainText(title))
			}
		}
		if title == "" {
			title = folder
		}
		boards = append(boards, apiBoard{Folder: folder, Color: color, Title: title})
	}
	return boards
}

type apiThread struct {
	Board    string `json:"board"`
	Thread   string `json:"thread"`
	Title    string `json:"title"`
	Count    *int   `json:"count"`
	LastNum  *int   `json:"last_num"`
	Locked   bool   `json:"locked"`
	Archived bool   `json:"archived"`
	Updated  *int64 `json:"updated"`
	URL      string `json:"url"`
}

func threadSummary(folder, fileName string, mtime int64, archived bool) apiThread {
	res := fileName[:len(fileName)-5]
	if archived {
		res = res[1:]
	}
	path := appPath(folder, fileName)
	if archived {
		path = archivedPath(folder, fileName)
	}
	title := ""
	if path != "" {
		title = strings.TrimSpace(plainText(readThreadTitle(path)))
	}
	var count, lastNum *int
	if !archived {
		if _, lastLines, replyCount, ok := readThreadExcerpt(path); ok {
			c := replyCount + 1 // 先頭行の1番を含む
			count = &c
			if len(lastLines) > 0 {
				if m := regexp.MustCompile(`<dt>(\d+)`).FindStringSubmatch(lastLines[len(lastLines)-1]); m != nil {
					n, _ := strconv.Atoi(m[1])
					lastNum = &n
				}
			}
		}
	}
	var updated *int64
	if mtime != 0 {
		updated = &mtime
	}
	return apiThread{
		Board: folder, Thread: res, Title: title, Count: count, LastNum: lastNum,
		Locked: threadIsLocked(folder, res), Archived: archived, Updated: updated,
		URL: "/" + folder + "/" + fileName,
	}
}

func apiThreadList(folder string, limit int, includeArchived bool) []apiThread {
	if limit < 1 {
		limit = 1
	}
	if limit > apiListMax {
		limit = apiListMax
	}
	files, oldNames := scanThreads(folder, includeArchived)
	out := []apiThread{}
	for _, f := range files {
		if len(out) >= limit {
			break
		}
		mt, _ := strconv.ParseInt(f.mt, 10, 64)
		out = append(out, threadSummary(folder, f.name, mt, false))
	}
	if includeArchived {
		for _, name := range oldNames {
			if len(out) >= limit {
				break
			}
			out = append(out, threadSummary(folder, name, 0, true))
		}
	}
	return out
}

// apiThreadPosts は (要約, レス, 状態) を返す。状態: "ok" / "locked" / "missing"。
func apiThreadPosts(folder, res string, since int) (apiThread, []apiPost, string) {
	if !allDigits(res) {
		return apiThread{}, nil, "missing"
	}
	live := appPath(folder, res+".html")
	var summary apiThread
	var content string
	var ok bool
	if fileRegularP(live) {
		mt, _ := fileMtimeOf(live)
		summary = threadSummary(folder, res+".html", mt, false)
		content, ok = readFileString(live)
	} else {
		archived := archivedPath(folder, "o"+res+".html")
		if archived == "" {
			return apiThread{}, nil, "missing"
		}
		summary = threadSummary(folder, "o"+res+".html", 0, true)
		if endsWithP(".gz", archived) {
			content, ok = gunzipToString(archived)
		} else {
			content, ok = readFileString(archived)
		}
	}
	if summary.Locked {
		return summary, nil, "locked"
	}
	if !ok {
		return apiThread{}, nil, "missing"
	}
	posts := []apiPost{}
	for _, line := range strings.Split(content, "\n") {
		if startsWithP("<form", line) {
			break
		}
		if p := parseResLine(line); p != nil && p.Num > since {
			posts = append(posts, *p)
		}
	}
	if summary.Count == nil && since == 0 {
		c := len(posts)
		summary.Count = &c
	}
	if len(posts) > 0 {
		n := posts[len(posts)-1].Num
		summary.LastNum = &n
	}
	return summary, posts, "ok"
}

func xmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;")
	return r.Replace(s)
}

type rssItem struct {
	title, link, category, pubdate string
}

func rssDocument(channelTitle, channelDesc string, items []rssItem) string {
	ttl := 5
	if rssInterval > 0 {
		ttl = rssInterval / 60
		if ttl < 1 {
			ttl = 1
		}
	}
	var b strings.Builder
	b.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<rss version=\"2.0\"><channel>\n")
	fmt.Fprintf(&b, "<title>%s</title>\n<link>%s</link>\n<description>%s</description>\n<language>ja</language>\n<ttl>%d</ttl>\n",
		xmlEscape(channelTitle), xmlEscape(urlbase), xmlEscape(channelDesc), ttl)
	for _, it := range items {
		fmt.Fprintf(&b, "<item><title>%s</title><link>%s</link><guid isPermaLink=\"true\">%s</guid><category>%s</category><pubDate>%s</pubDate></item>\n",
			xmlEscape(it.title), xmlEscape(it.link), xmlEscape(it.link), xmlEscape(it.category), it.pubdate)
	}
	b.WriteString("</channel></rss>\n")
	return b.String()
}

func resCreatedEpoch(res string) (int64, bool) {
	if len(res) != 12 || !allDigits(res) {
		return 0, false
	}
	n := func(a, b int) int { v, _ := strconv.Atoi(res[a:b]); return v }
	epoch := jstToEpoch(2000+n(0, 2), n(2, 4), n(4, 6), n(6, 8), n(8, 10), n(10, 12))
	return epoch, true
}

func refreshFeeds() bool {
	if !rssEnabled {
		return false
	}
	type entry struct {
		summary    apiThread
		boardTitle string
	}
	var entries []entry
	for _, board := range boardsList() {
		files, _ := scanThreads(board.Folder, false)
		for _, f := range files {
			mt, _ := strconv.ParseInt(f.mt, 10, 64)
			entries = append(entries, entry{threadSummary(board.Folder, f.name, mt, false), board.Title})
		}
	}
	base := urlbase
	if !strings.HasSuffix(base, "/") {
		base += "/"
	}
	linkOf := func(s apiThread) string { return base + strings.TrimPrefix(s.URL, "/") }
	rfc822 := func(epoch int64) string {
		return time.Unix(epoch, 0).UTC().Format("Mon, 02 Jan 2006 15:04:05 GMT")
	}

	byCreated := append([]entry{}, entries...)
	sort.SliceStable(byCreated, func(i, j int) bool {
		return byCreated[i].summary.Thread > byCreated[j].summary.Thread
	})
	if len(byCreated) > rssMaxItems {
		byCreated = byCreated[:rssMaxItems]
	}
	var newItems []rssItem
	for _, e := range byCreated {
		epoch, ok := resCreatedEpoch(e.summary.Thread)
		if !ok && e.summary.Updated != nil {
			epoch = *e.summary.Updated
		}
		newItems = append(newItems, rssItem{e.summary.Title, linkOf(e.summary), e.boardTitle, rfc822(epoch)})
	}

	byUpdated := append([]entry{}, entries...)
	sort.SliceStable(byUpdated, func(i, j int) bool {
		var a, b int64
		if byUpdated[i].summary.Updated != nil {
			a = *byUpdated[i].summary.Updated
		}
		if byUpdated[j].summary.Updated != nil {
			b = *byUpdated[j].summary.Updated
		}
		return a > b
	})
	if len(byUpdated) > rssMaxItems {
		byUpdated = byUpdated[:rssMaxItems]
	}
	var updItems []rssItem
	for _, e := range byUpdated {
		title := e.summary.Title
		if e.summary.LastNum != nil {
			title = fmt.Sprintf("【%d番】%s", *e.summary.LastNum, title)
		}
		var epoch int64
		if e.summary.Updated != nil {
			epoch = *e.summary.Updated
		}
		updItems = append(updItems, rssItem{title, linkOf(e.summary), e.boardTitle, rfc822(epoch)})
	}

	ok1 := writeFileAtomic(appPath(rssNewFile), rssDocument(
		amezoName+"｜全板の新着スレッド",
		fmt.Sprintf("全板の新着スレッドを作成順に最大%d件配信します。", rssMaxItems), newItems))
	ok2 := writeFileAtomic(appPath(rssUpdatesFile), rssDocument(
		amezoName+"｜全板のスレ更新",
		fmt.Sprintf("全板でレスが付いたスレを更新順に最大%d件配信します。", rssMaxItems), updItems))
	return ok1 && ok2
}

// maybeRefreshFeeds は投稿処理の中からだけ呼ぶ。外部から生成を起こす口は作らない。
func maybeRefreshFeeds() bool {
	if !rssEnabled {
		return false
	}
	fresh := func() bool {
		if rssInterval <= 0 {
			return false
		}
		mt, ok := fileMtimeOf(appPath(rssNewFile))
		return ok && epochNow()-mt < int64(rssInterval)
	}
	if fresh() {
		return false
	}
	lock, err := os.OpenFile(appPath(".rss.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return false
	}
	defer lock.Close()
	if syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return false
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	if fresh() {
		return false
	}
	return refreshFeeds()
}

func apiJSONResponse(status int, payload any, etag string) *response {
	body, _ := json.Marshal(payload)
	headers := []headerPair{
		{"Content-Type", "application/json; charset=UTF-8"},
		{"Cache-Control", "no-cache"},
		{"X-Content-Type-Options", "nosniff"},
	}
	if etag != "" {
		headers = append(headers, headerPair{"ETag", `"` + etag + `"`})
	}
	return &response{status: status, headers: headers, body: string(body)}
}

func apiFail(status int, message string) *response {
	return apiJSONResponse(status, map[string]any{"ok": false, "error": message}, "")
}

func handleAPI(req *request) *response {
	return runHandler(func() *response {
		if !apiEnabled {
			return apiFail(404, "API は無効です")
		}
		if req.method != "GET" && req.method != "HEAD" {
			return apiFail(405, "読み取り専用です")
		}
		params := parseParams(req.queryString)
		etagOf := func(payload any) string {
			body, _ := json.Marshal(payload)
			sum := sha256.Sum256(body)
			return hex.EncodeToString(sum[:])[:32]
		}
		respond := func(payload any) *response {
			etag := etagOf(payload)
			if strings.Trim(req.header("If-None-Match"), `"`) == etag {
				return &response{status: 304, headers: []headerPair{
					{"ETag", `"` + etag + `"`}, {"Cache-Control", "no-cache"}}}
			}
			return apiJSONResponse(200, payload, etag)
		}

		if formHas(params, "boards") {
			boards := boardsList()
			for i := range boards {
				files, _ := scanThreads(boards[i].Folder, false)
				n := len(files)
				boards[i].Threads = &n
			}
			if boards == nil {
				boards = []apiBoard{}
			}
			return respond(map[string]any{"ok": true, "boards": boards})
		}

		board := formGet(params, "board")
		if board == "" || strings.Contains(board, "/") || strings.Contains(board, "..") || !isBoard(board) {
			return apiFail(400, "板名が不正です")
		}
		if !formHas(params, "thread") {
			limit := 50
			if v := formGet(params, "limit"); v != "" {
				n, err := strconv.Atoi(v)
				if err != nil {
					return apiFail(400, "limit が不正です")
				}
				limit = n
			}
			includeArchived := formGet(params, "archived") == "1" || formGet(params, "archived") == "true"
			return respond(map[string]any{
				"ok": true, "board": board,
				"threads": apiThreadList(board, limit, includeArchived),
			})
		}

		since := 0
		if v := formGet(params, "since"); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 {
				return apiFail(400, "since が不正です")
			}
			since = n
		}
		summary, posts, state := apiThreadPosts(board, formGet(params, "thread"), since)
		switch state {
		case "missing":
			return apiFail(404, "スレッドがありません")
		case "locked":
			return apiJSONResponse(403, map[string]any{
				"ok": false, "error": "鍵つきスレッドの本文は API では出しません",
				"thread": summary}, "")
		}
		return respond(map[string]any{"ok": true, "thread": summary, "posts": posts})
	})
}

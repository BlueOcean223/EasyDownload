// 临时短路说明（有待观察）：抖音官方 douyin-open-cli 在 v1.0.12 版本中移除了
// comment list、comment reply-list、video get 等评论与作品详情命令，
// 桌面端前端与 App 入口已暂时隐藏/短路，本文件评论扫描实现暂予保留以便后续观察官方是否恢复。
package douyin

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"EasyDownload/internal/infra/douyincli"
)

const (
	CommentModeTop   = "top"
	CommentModeSmart = "smart"
	CommentModeAll   = "all"

	defaultCommentPageSize      = 50
	defaultMaxCommentPages      = 20
	defaultSmartMaxReplyThreads = 200
	defaultAllMaxReplyThreads   = 500
	defaultReplyScanConcurrency = 5
	maxCachedCommentScans       = 16
	cachedCommentScanTTL        = 30 * time.Minute
	maxCommentTextPreviewRunes  = 120
	maxReplyPagesPerParent      = 10
)

var replyPriorityKeywords = []string{
	"壁纸", "原图", "求图", "求", "屏保", "头像", "图", "张",
	"第一", "第二", "第三", "第四", "第五", "最后", "主包", "爱播", "主播", "博主",
}

var shareAuthorRegexp = regexp.MustCompile(`【([^】]{1,60})的作品】`)

// CommentScanOptions configures how Douyin comments and replies are scanned for images.
type CommentScanOptions struct {
	Mode            string `json:"mode"`                      // "top" | "smart" | "all"
	AuthorOnly      bool   `json:"authorOnly"`                // Only include images posted by the video author
	MaxPages        int    `json:"maxPages,omitempty"`        // Max top-level comment pages (50/page)
	MaxReplyThreads int    `json:"maxReplyThreads,omitempty"` // Max reply threads to scan
}

// CommentImage represents one watermark-free image discovered in Douyin comments or replies.
// Field names URL/Width/Height intentionally match frontend DisplayImage for grid & modal reuse.
type CommentImage struct {
	CommentID       string   `json:"commentId"`
	ParentCommentID string   `json:"parentCommentId,omitempty"`
	IsReply         bool     `json:"isReply"`
	IsAuthor        bool     `json:"isAuthor"`
	Author          string   `json:"author"`
	Text            string   `json:"text,omitempty"`
	DiggCount       int64    `json:"diggCount"`
	CreateTime      int64    `json:"createTime,omitempty"`
	URI             string   `json:"uri,omitempty"`
	ThumbURL        string   `json:"thumbUrl"`
	URL             string   `json:"URL"`
	FallbackURLs    []string `json:"fallbackUrls,omitempty"`
	Width           int      `json:"Width"`
	Height          int      `json:"Height"`
}

// CommentScanProgress reports live comment scanning progress to the frontend.
type CommentScanProgress struct {
	ScanID       string `json:"scanId"`
	Stage        string `json:"stage"` // "top_comments" | "replies" | "done"
	TopScanned   int    `json:"topScanned"`
	TotalHint    int64  `json:"totalHint"`
	RepliesDone  int    `json:"repliesDone"`
	RepliesTotal int    `json:"repliesTotal"`
	ImagesFound  int    `json:"imagesFound"`
}

// CommentScanResult is returned after scanning a Douyin item's comments for watermark-free images.
type CommentScanResult struct {
	ScanID         string         `json:"scanId"`
	AwemeID        string         `json:"awemeId"`
	Title          string         `json:"title"`
	Author         string         `json:"author,omitempty"`
	Cover          string         `json:"cover,omitempty"`
	TotalComments  int64          `json:"totalComments"`
	ScannedTop     int            `json:"scannedTop"`
	ScannedReplies int            `json:"scannedReplies"`
	Images         []CommentImage `json:"images"`
	Warnings       []string       `json:"warnings,omitempty"`
}

type cachedCommentScan struct {
	result    *CommentScanResult
	createdAt time.Time
}

// CommentScanner scans Douyin comments via douyin-open-cli and caches recent scans in memory
// so download tasks reference backend-authoritative URLs without re-scanning reply threads.
type CommentScanner struct {
	parser *Parser
	cli    douyincli.Client

	mu           sync.Mutex
	activeCancel context.CancelFunc
	activeScanID uint64
	cache        map[string]cachedCommentScan
}

// NewCommentScanner creates a scanner backed by a Douyin parser and CLI client.
func NewCommentScanner(parser *Parser, cli douyincli.Client) *CommentScanner {
	if parser == nil {
		parser = NewParser()
	}
	return &CommentScanner{
		parser: parser,
		cli:    cli,
		cache:  make(map[string]cachedCommentScan),
	}
}

// CancelActive cancels any in-flight comment scan.
func (s *CommentScanner) CancelActive() {
	s.mu.Lock()
	cancel := s.activeCancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// LookupScan returns a previously scanned result by scanID if still cached and fresh.
func (s *CommentScanner) LookupScan(scanID string) (*CommentScanResult, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneCacheLocked(time.Now())
	entry, ok := s.cache[strings.TrimSpace(scanID)]
	if !ok || entry.result == nil {
		return nil, false
	}
	return entry.result, true
}

// Scan parses shareText to aweme_id and scans comments/replies for watermark-free images.
// Stickers are intentionally excluded.
func (s *CommentScanner) Scan(
	parentCtx context.Context,
	shareText string,
	opts CommentScanOptions,
	onProgress func(CommentScanProgress),
) (*CommentScanResult, error) {
	if s.cli == nil || !s.cli.IsAvailable() {
		return nil, douyincli.ErrNotInstalled
	}
	if parentCtx == nil {
		parentCtx = context.Background()
	}

	awemeID, err := s.parser.Parse(shareText)
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithCancel(parentCtx)
	s.mu.Lock()
	if s.activeCancel != nil {
		s.activeCancel()
	}
	s.activeScanID++
	currentScanID := s.activeScanID
	s.activeCancel = cancel
	s.mu.Unlock()
	defer func() {
		cancel()
		s.mu.Lock()
		if s.activeScanID == currentScanID {
			s.activeCancel = nil
		}
		s.mu.Unlock()
	}()

	status, err := s.cli.Status(ctx)
	if err != nil {
		return nil, err
	}
	if !status.CommentsReady {
		return nil, douyincli.ErrAuthRequired
	}

	scanID := newCommentScanID()
	mode := normalizeCommentScanMode(opts.Mode)
	maxPages := opts.MaxPages
	if maxPages <= 0 {
		maxPages = defaultMaxCommentPages
	}

	fallbackAuthor := extractAuthorFromShareText(shareText)
	videoMeta, _ := s.cli.GetVideoMeta(ctx, awemeID)
	if videoMeta == nil {
		videoMeta = &douyincli.VideoMeta{}
	}

	var emitMu sync.Mutex
	emit := func(p CommentScanProgress) {
		if onProgress != nil {
			p.ScanID = scanID
			emitMu.Lock()
			onProgress(p)
			emitMu.Unlock()
		}
	}

	// 1. Paginate top-level comments.
	cursor := "0"
	topComments := make([]douyincli.RawComment, 0, 128)
	seenCIDs := make(map[string]struct{}, 128)
	totalComments := videoMeta.CommentCount
	warnings := make([]string, 0, 4)
	hitPageLimit := false

	for pageIdx := 0; pageIdx < maxPages; pageIdx++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		page, err := s.cli.CommentList(ctx, awemeID, defaultCommentPageSize, cursor)
		if err != nil {
			return nil, err
		}
		if page.Total > totalComments {
			totalComments = page.Total
		}
		for _, c := range page.Comments {
			if c.CID == "" {
				continue
			}
			if _, dup := seenCIDs[c.CID]; dup {
				continue
			}
			seenCIDs[c.CID] = struct{}{}
			topComments = append(topComments, c)
		}
		emit(CommentScanProgress{
			Stage:      "top_comments",
			TopScanned: len(topComments),
			TotalHint:  totalComments,
		})
		nextCursor := strconv.FormatInt(page.Cursor, 10)
		if !page.HasMore || len(page.Comments) == 0 || nextCursor == cursor {
			break
		}
		cursor = nextCursor
		if pageIdx+1 == maxPages {
			hitPageLimit = true
		}
	}

	if hitPageLimit {
		warnings = append(warnings, fmt.Sprintf("已达到一级评论扫描页数上限（%d 页，共 %d 条一级评论）", maxPages, len(topComments)))
	}

	// 2. Collect top-level & inline reply images (no stickers).
	var collectMu sync.Mutex
	seenURIs := make(map[string]struct{}, 64)
	images := make([]CommentImage, 0, 32)

	addFromComment := func(c douyincli.RawComment, parentCID string, isReply bool) {
		if len(c.Images) == 0 {
			return
		}
		isAuthor := matchCommentAuthor(c, videoMeta.AuthorOpenUID, fallbackAuthor)
		if opts.AuthorOnly && !isAuthor {
			return
		}
		text := truncateRunes(strings.TrimSpace(c.Text), maxCommentTextPreviewRunes)

		collectMu.Lock()
		defer collectMu.Unlock()
		for _, rawImg := range c.Images {
			if len(rawImg.OriginURLs) == 0 {
				continue
			}
			dedupKey := rawImg.URI
			if dedupKey == "" {
				dedupKey = rawImg.OriginURLs[0]
			}
			if _, exists := seenURIs[dedupKey]; exists {
				continue
			}
			seenURIs[dedupKey] = struct{}{}

			thumb := rawImg.ThumbURL
			if thumb == "" {
				thumb = rawImg.OriginURLs[0]
			}
			var fallbacks []string
			if len(rawImg.OriginURLs) > 1 {
				fallbacks = append([]string(nil), rawImg.OriginURLs[1:]...)
			}
			images = append(images, CommentImage{
				CommentID:       c.CID,
				ParentCommentID: parentCID,
				IsReply:         isReply,
				IsAuthor:        isAuthor,
				Author:          c.UserNickname,
				Text:            text,
				DiggCount:       c.DiggCount,
				CreateTime:      c.CreateTime,
				URI:             rawImg.URI,
				ThumbURL:        thumb,
				URL:             rawImg.OriginURLs[0],
				FallbackURLs:    fallbacks,
				Width:           rawImg.Width,
				Height:          rawImg.Height,
			})
		}
	}

	for _, c := range topComments {
		addFromComment(c, "", false)
		for _, inlineReply := range c.InlineReplies {
			addFromComment(inlineReply, c.CID, true)
		}
	}

	// 3. Concurrently scan reply threads based on mode.
	candidates := selectReplyCandidates(topComments, mode, opts.MaxReplyThreads)
	if mode != CommentModeTop && len(topComments) > len(candidates) {
		warnings = append(warnings, fmt.Sprintf("已优先扫描 %d 条高相关楼中楼（跳过 %d 条低优先级评论，可切换「全量楼中楼」扫描更多）", len(candidates), len(topComments)-len(candidates)))
	}

	var repliesDone atomic.Int64
	var replyFailures atomic.Int64
	var authErrOnce sync.Once
	var authErr error

	if len(candidates) > 0 {
		emit(CommentScanProgress{
			Stage:        "replies",
			TopScanned:   len(topComments),
			TotalHint:    totalComments,
			RepliesDone:  0,
			RepliesTotal: len(candidates),
			ImagesFound:  len(images),
		})

		replyCtx, cancelReplies := context.WithCancel(ctx)
		defer cancelReplies()

		sem := make(chan struct{}, defaultReplyScanConcurrency)
		var wg sync.WaitGroup

		for _, parentCID := range candidates {
			if replyCtx.Err() != nil {
				break
			}
			parentCID := parentCID
			wg.Add(1)
			go func() {
				defer wg.Done()
				select {
				case sem <- struct{}{}:
				case <-replyCtx.Done():
					return
				}
				defer func() { <-sem }()

				replies, err := s.fetchAllReplies(replyCtx, awemeID, parentCID)
				if err != nil {
					if errors.Is(err, douyincli.ErrAuthRequired) {
						authErrOnce.Do(func() {
							authErr = err
							cancelReplies()
						})
						return
					}
					if replyCtx.Err() == nil {
						replyFailures.Add(1)
					}
				} else {
					for _, reply := range replies {
						addFromComment(reply, parentCID, true)
					}
				}

				done := int(repliesDone.Add(1))
				collectMu.Lock()
				imgCount := len(images)
				collectMu.Unlock()
				emit(CommentScanProgress{
					Stage:        "replies",
					TopScanned:   len(topComments),
					TotalHint:    totalComments,
					RepliesDone:  done,
					RepliesTotal: len(candidates),
					ImagesFound:  imgCount,
				})
			}()
		}
		wg.Wait()
	}

	if authErr != nil {
		return nil, authErr
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if failed := replyFailures.Load(); failed > 0 {
		warnings = append(warnings, fmt.Sprintf("有 %d 条楼中楼回复获取失败已跳过", failed))
	}

	// Deterministic priority sort: author images first, then likes desc, then comment ID asc.
	sort.Slice(images, func(i, j int) bool {
		if images[i].IsAuthor != images[j].IsAuthor {
			return images[i].IsAuthor
		}
		if images[i].DiggCount != images[j].DiggCount {
			return images[i].DiggCount > images[j].DiggCount
		}
		return images[i].CommentID < images[j].CommentID
	})

	authorName := fallbackAuthor
	if authorName == "" {
		for _, img := range images {
			if img.IsAuthor && img.Author != "" {
				authorName = img.Author
				break
			}
		}
	}
	title := strings.TrimSpace(videoMeta.Title)
	if title == "" {
		title = "douyin_" + awemeID
	}

	result := &CommentScanResult{
		ScanID:         scanID,
		AwemeID:        awemeID,
		Title:          title,
		Author:         authorName,
		Cover:          videoMeta.Cover,
		TotalComments:  totalComments,
		ScannedTop:     len(topComments),
		ScannedReplies: int(repliesDone.Load()),
		Images:         images,
		Warnings:       warnings,
	}

	s.storeScan(result)
	emit(CommentScanProgress{
		Stage:        "done",
		TopScanned:   len(topComments),
		TotalHint:    totalComments,
		RepliesDone:  len(candidates),
		RepliesTotal: len(candidates),
		ImagesFound:  len(images),
	})
	return result, nil
}

func (s *CommentScanner) fetchAllReplies(ctx context.Context, awemeID, commentID string) ([]douyincli.RawComment, error) {
	cursor := "0"
	replies := make([]douyincli.RawComment, 0, 8)
	seen := make(map[string]struct{}, 8)
	for pageIdx := 0; pageIdx < maxReplyPagesPerParent; pageIdx++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		page, err := s.cli.CommentReplyList(ctx, awemeID, commentID, defaultCommentPageSize, cursor)
		if err != nil {
			return nil, err
		}
		for _, r := range page.Comments {
			if r.CID == "" {
				continue
			}
			if _, ok := seen[r.CID]; ok {
				continue
			}
			seen[r.CID] = struct{}{}
			replies = append(replies, r)
		}
		nextCursor := strconv.FormatInt(page.Cursor, 10)
		if !page.HasMore || len(page.Comments) == 0 || nextCursor == cursor {
			break
		}
		cursor = nextCursor
	}
	return replies, nil
}

func (s *CommentScanner) storeScan(result *CommentScanResult) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	s.pruneCacheLocked(now)
	if len(s.cache) >= maxCachedCommentScans {
		var oldestKey string
		var oldestTime time.Time
		for k, v := range s.cache {
			if oldestKey == "" || v.createdAt.Before(oldestTime) {
				oldestKey = k
				oldestTime = v.createdAt
			}
		}
		if oldestKey != "" {
			delete(s.cache, oldestKey)
		}
	}
	s.cache[result.ScanID] = cachedCommentScan{
		result:    result,
		createdAt: now,
	}
}

func (s *CommentScanner) pruneCacheLocked(now time.Time) {
	for k, v := range s.cache {
		if now.Sub(v.createdAt) > cachedCommentScanTTL {
			delete(s.cache, k)
		}
	}
}

func normalizeCommentScanMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case CommentModeTop:
		return CommentModeTop
	case CommentModeAll:
		return CommentModeAll
	default:
		return CommentModeSmart
	}
}

func selectReplyCandidates(topComments []douyincli.RawComment, mode string, maxThreads int) []string {
	switch mode {
	case CommentModeTop:
		return nil
	case CommentModeAll:
		capLimit := maxThreads
		if capLimit <= 0 {
			capLimit = defaultAllMaxReplyThreads
		}
		n := len(topComments)
		if n > capLimit {
			n = capLimit
		}
		out := make([]string, 0, n)
		for i := 0; i < n; i++ {
			out = append(out, topComments[i].CID)
		}
		return out
	default:
		capLimit := maxThreads
		if capLimit <= 0 {
			capLimit = defaultSmartMaxReplyThreads
		}
		if len(topComments) <= capLimit {
			out := make([]string, 0, len(topComments))
			for _, c := range topComments {
				out = append(out, c.CID)
			}
			return out
		}
		type scored struct {
			hasKW bool
			digg  int64
			cid   string
		}
		items := make([]scored, 0, len(topComments))
		for _, c := range topComments {
			items = append(items, scored{
				hasKW: hasReplyPriorityKeyword(c.Text),
				digg:  c.DiggCount,
				cid:   c.CID,
			})
		}
		sort.Slice(items, func(i, j int) bool {
			if items[i].hasKW != items[j].hasKW {
				return items[i].hasKW
			}
			if items[i].digg != items[j].digg {
				return items[i].digg > items[j].digg
			}
			return items[i].cid < items[j].cid
		})
		out := make([]string, 0, capLimit)
		for i := 0; i < capLimit; i++ {
			out = append(out, items[i].cid)
		}
		return out
	}
}

func hasReplyPriorityKeyword(text string) bool {
	for _, kw := range replyPriorityKeywords {
		if strings.Contains(text, kw) {
			return true
		}
	}
	return false
}

func matchCommentAuthor(c douyincli.RawComment, authorOpenUID, fallbackAuthorName string) bool {
	if authorOpenUID != "" && c.UserOpenUID != "" {
		return authorOpenUID == c.UserOpenUID
	}
	if fallbackAuthorName != "" && strings.TrimSpace(c.UserNickname) != "" {
		return strings.TrimSpace(fallbackAuthorName) == strings.TrimSpace(c.UserNickname)
	}
	return false
}

func extractAuthorFromShareText(input string) string {
	matches := shareAuthorRegexp.FindStringSubmatch(input)
	if len(matches) < 2 {
		return ""
	}
	return strings.TrimSpace(matches[1])
}

func truncateRunes(s string, maxRunes int) string {
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes])
}

func newCommentScanID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err == nil {
		return "dyc_" + hex.EncodeToString(b[:])
	}
	return fmt.Sprintf("dyc_%d", time.Now().UnixNano())
}

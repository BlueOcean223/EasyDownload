package bilibili

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"EasyDownload/internal/infra/logger"
)

const (
	maxBilibiliExtendedParts = 10_000
	playlistViewConcurrency  = 4
)

var (
	mediaListRedirectRegex = regexp.MustCompile(`(?i)space\.bilibili\.com/(\d+)/channel/(collection|series)detail\?sid=(\d+)`)
	gongfangItemsNameRegex = regexp.MustCompile(`"itemsName"\s*:\s*"((?:\\.|[^"\\])*)"`)
)

// GetInfoByInput resolves any supported Bilibili input (b23.tv short link,
// share text, BV/av/festival video, bangumi, collection, series, medialist,
// cheese course, or gongfang order) and populates preview streams for the
// current part when applicable.
func (bd *BilibiliDownloader) GetInfoByInput(rawURL string) (*BilibiliVideo, error) {
	parsed, err := bd.resolveAndParseInput(rawURL)
	if err != nil {
		return nil, err
	}
	return bd.resolveParsedInput(parsed, true)
}

// GetInfoWithAllPartsByInput resolves any supported Bilibili input. For ordinary
// multi-P videos it fetches stream info for all parts (for size estimates in the
// part selector); for bangumi, playlists, cheese courses, and gongfang orders it
// keeps stream loading lazy so large lists do not trigger bulk playurl requests.
func (bd *BilibiliDownloader) GetInfoWithAllPartsByInput(rawURL string) (*BilibiliVideo, error) {
	parsed, err := bd.resolveAndParseInput(rawURL)
	if err != nil {
		return nil, err
	}
	if parsed.Kind != ContentTypeVideo {
		return bd.resolveParsedInput(parsed, true)
	}

	video, err := bd.GetVideoInfoWithParts(parsed.ID)
	if err != nil {
		return nil, err
	}
	if video.IsBangumi {
		return video, nil
	}

	currentIndex := clampPartIndex(parsed.Page-1, len(video.Parts))
	video.CurrentPartIndex = currentIndex

	if err := bd.GetAllPartsStreams(video); err != nil {
		logger.Debug("Failed to get all parts streams: %v", err)
	}

	if len(video.Parts) > 0 {
		if len(video.Parts[currentIndex].Streams) > 0 {
			video.Streams = video.Parts[currentIndex].Streams
		} else if streams, err := bd.GetPartStreams(video, currentIndex); err == nil {
			video.Streams = streams
			video.Parts[currentIndex].Streams = streams
		}
	}

	return video, nil
}

// GetInfoForDownloadByInput resolves metadata and parts list for task creation
// without eagerly fetching playurl streams (the task adapter always refreshes
// fresh playurl / signed URLs at execution time).
func (bd *BilibiliDownloader) GetInfoForDownloadByInput(rawURL string) (*BilibiliVideo, error) {
	parsed, err := bd.resolveAndParseInput(rawURL)
	if err != nil {
		return nil, err
	}
	return bd.resolveParsedInput(parsed, false)
}

func (bd *BilibiliDownloader) resolveAndParseInput(rawURL string) (*ParsedInput, error) {
	resolved, err := bd.ResolveInputURL(rawURL)
	if err != nil {
		return nil, err
	}
	return bd.ParseInput(resolved)
}

func (bd *BilibiliDownloader) resolveParsedInput(parsed *ParsedInput, fetchCurrentStreams bool) (*BilibiliVideo, error) {
	switch parsed.Kind {
	case ContentTypeVideo:
		if fetchCurrentStreams {
			return bd.GetVideoInfoWithPage(parsed.ID, parsed.Page)
		}
		video, err := bd.GetVideoInfoWithParts(parsed.ID)
		if err != nil {
			return nil, err
		}
		if !video.IsBangumi && len(video.Parts) > 0 {
			video.CurrentPartIndex = clampPartIndex(parsed.Page-1, len(video.Parts))
		}
		return video, nil
	case ContentTypeBangumi:
		return bd.GetBangumiInfoByID(parsed.IDKind, parsed.ID)
	case ContentTypeCollection:
		return bd.getCollectionInfo(parsed.Mid, parsed.ID, fetchCurrentStreams)
	case ContentTypeSeries:
		return bd.getSeriesInfo(parsed.Mid, parsed.ID, fetchCurrentStreams)
	case ContentTypeMediaList:
		return bd.getMediaListInfo(parsed.RawURL, parsed.ID, fetchCurrentStreams)
	case ContentTypeCheese:
		return bd.getCheeseInfoByID(parsed.IDKind, parsed.ID, fetchCurrentStreams)
	case ContentTypeGongfang:
		return bd.GetGongfangInfo(parsed.ID)
	default:
		return nil, fmt.Errorf("unsupported Bilibili content kind: %s", parsed.Kind)
	}
}

func clampPartIndex(index, length int) int {
	if length <= 0 || index < 0 {
		return 0
	}
	if index >= length {
		return length - 1
	}
	return index
}

// ==================== Playlists (Collection / Series / MediaList) ====================

// GetCollectionInfo fetches a Bilibili space collection (合集) and expands its
// videos into downloadable parts.
func (bd *BilibiliDownloader) GetCollectionInfo(mid, seasonID string) (*BilibiliVideo, error) {
	return bd.getCollectionInfo(mid, seasonID, true)
}

func (bd *BilibiliDownloader) getCollectionInfo(mid, seasonID string, fetchCurrentStreams bool) (*BilibiliVideo, error) {
	title, cover, bvids, err := bd.fetchCollectionBVIDs(context.Background(), mid, seasonID)
	if err != nil {
		return nil, err
	}
	return bd.buildPlaylistVideo(context.Background(), ContentTypeCollection, title, cover, bvids, fetchCurrentStreams)
}

// GetSeriesInfo fetches a Bilibili space series (系列) and expands its videos
// into downloadable parts.
func (bd *BilibiliDownloader) GetSeriesInfo(mid, seriesID string) (*BilibiliVideo, error) {
	return bd.getSeriesInfo(mid, seriesID, true)
}

func (bd *BilibiliDownloader) getSeriesInfo(mid, seriesID string, fetchCurrentStreams bool) (*BilibiliVideo, error) {
	title, cover, bvids, err := bd.fetchSeriesBVIDs(context.Background(), mid, seriesID)
	if err != nil {
		return nil, err
	}
	return bd.buildPlaylistVideo(context.Background(), ContentTypeSeries, title, cover, bvids, fetchCurrentStreams)
}

// GetMediaListInfo fetches a Bilibili web playlist (/list/{up_id}), detecting
// HTML redirects to space collections/series before falling back to the
// medialist API.
func (bd *BilibiliDownloader) GetMediaListInfo(rawURL, upID string) (*BilibiliVideo, error) {
	return bd.getMediaListInfo(rawURL, upID, true)
}

func (bd *BilibiliDownloader) getMediaListInfo(rawURL, upID string, fetchCurrentStreams bool) (*BilibiliVideo, error) {
	ctx := context.Background()
	sessData := strings.TrimSpace(bd.GetSessData())

	if strings.TrimSpace(rawURL) != "" {
		if html, err := bd.doText(ctx, rawURL, sessData); err == nil {
			if matches := mediaListRedirectRegex.FindStringSubmatch(html); len(matches) == 4 {
				mid, kind, sid := matches[1], matches[2], matches[3]
				if strings.EqualFold(kind, "collection") {
					return bd.getCollectionInfo(mid, sid, fetchCurrentStreams)
				}
				return bd.getSeriesInfo(mid, sid, fetchCurrentStreams)
			}
		}
	}

	title, bvids, err := bd.fetchMediaListBVIDs(ctx, upID)
	if err != nil {
		return nil, err
	}
	return bd.buildPlaylistVideo(ctx, ContentTypeMediaList, title, "", bvids, fetchCurrentStreams)
}

func (bd *BilibiliDownloader) fetchCollectionBVIDs(ctx context.Context, mid, seasonID string) (title, cover string, bvids []string, err error) {
	title = fmt.Sprintf("bilibili_collection_%s", seasonID)
	sessData := strings.TrimSpace(bd.GetSessData())
	seen := make(map[string]struct{})

	for page := 1; page <= 99; page++ {
		query := url.Values{}
		query.Set("mid", mid)
		query.Set("season_id", seasonID)
		query.Set("sort_reverse", "false")
		query.Set("page_num", strconv.Itoa(page))
		query.Set("page_size", "99")
		apiURL := "https://api.bilibili.com/x/polymer/web-space/seasons_archives_list?" + query.Encode()

		body, reqErr := bd.doAPIJSON(ctx, apiURL, sessData)
		if reqErr != nil {
			if page == 1 {
				return "", "", nil, reqErr
			}
			break
		}

		var result struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
			Data    struct {
				Meta struct {
					Name  string `json:"name"`
					Cover string `json:"cover"`
					Total int    `json:"total"`
				} `json:"meta"`
				Page struct {
					Total int `json:"total"`
				} `json:"page"`
				Archives []struct {
					BVID string `json:"bvid"`
					Pic  string `json:"pic"`
				} `json:"archives"`
			} `json:"data"`
		}
		if err := json.Unmarshal(body, &result); err != nil {
			if page == 1 {
				return "", "", nil, err
			}
			break
		}
		if result.Code != 0 {
			if page == 1 {
				return "", "", nil, &bilibiliAPIError{Code: result.Code, Message: result.Message}
			}
			break
		}
		if name := strings.TrimSpace(result.Data.Meta.Name); name != "" {
			title = name
		}
		if cover == "" && strings.TrimSpace(result.Data.Meta.Cover) != "" {
			cover = strings.TrimSpace(result.Data.Meta.Cover)
		}
		if len(result.Data.Archives) == 0 {
			break
		}
		added := 0
		for _, archive := range result.Data.Archives {
			bvid := strings.TrimSpace(archive.BVID)
			if bvid == "" {
				continue
			}
			if cover == "" && strings.TrimSpace(archive.Pic) != "" {
				cover = strings.TrimSpace(archive.Pic)
			}
			if _, ok := seen[bvid]; ok {
				continue
			}
			seen[bvid] = struct{}{}
			bvids = append(bvids, bvid)
			added++
			if len(bvids) > maxBilibiliExtendedParts {
				return "", "", nil, fmt.Errorf("bilibili collection exceeds maximum part limit (%d)", maxBilibiliExtendedParts)
			}
		}
		total := firstNonZeroInt(result.Data.Page.Total, result.Data.Meta.Total)
		if added == 0 || (total > 0 && len(bvids) >= total) {
			break
		}
	}

	if len(bvids) == 0 {
		return "", "", nil, fmt.Errorf("bilibili collection has no videos")
	}
	return title, cover, bvids, nil
}

func (bd *BilibiliDownloader) fetchSeriesBVIDs(ctx context.Context, mid, seriesID string) (title, cover string, bvids []string, err error) {
	title = fmt.Sprintf("bilibili_series_%s", seriesID)
	sessData := strings.TrimSpace(bd.GetSessData())

	metaURL := "https://api.bilibili.com/x/series/series?series_id=" + url.QueryEscape(seriesID)
	if body, metaErr := bd.doAPIJSON(ctx, metaURL, sessData); metaErr == nil {
		var metaResult struct {
			Code int `json:"code"`
			Data struct {
				Name string `json:"name"`
				Meta struct {
					Name string `json:"name"`
				} `json:"meta"`
			} `json:"data"`
		}
		if json.Unmarshal(body, &metaResult) == nil && metaResult.Code == 0 {
			if name := selectString(strings.TrimSpace(metaResult.Data.Meta.Name), strings.TrimSpace(metaResult.Data.Name)); name != "" {
				title = name
			}
		}
	}

	seen := make(map[string]struct{})
	for page := 1; page <= 99; page++ {
		query := url.Values{}
		query.Set("mid", mid)
		query.Set("series_id", seriesID)
		query.Set("only_normal", "true")
		query.Set("sort", "desc")
		query.Set("pn", strconv.Itoa(page))
		query.Set("ps", "99")
		apiURL := "https://api.bilibili.com/x/series/archives?" + query.Encode()

		body, reqErr := bd.doAPIJSON(ctx, apiURL, sessData)
		if reqErr != nil {
			if page == 1 {
				return "", "", nil, reqErr
			}
			break
		}

		var result struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
			Data    struct {
				Page struct {
					Total int `json:"total"`
				} `json:"page"`
				Archives []struct {
					BVID string `json:"bvid"`
					Pic  string `json:"pic"`
				} `json:"archives"`
			} `json:"data"`
		}
		if err := json.Unmarshal(body, &result); err != nil {
			if page == 1 {
				return "", "", nil, err
			}
			break
		}
		if result.Code != 0 {
			if page == 1 {
				return "", "", nil, &bilibiliAPIError{Code: result.Code, Message: result.Message}
			}
			break
		}
		if len(result.Data.Archives) == 0 {
			break
		}
		added := 0
		for _, archive := range result.Data.Archives {
			bvid := strings.TrimSpace(archive.BVID)
			if bvid == "" {
				continue
			}
			if cover == "" && strings.TrimSpace(archive.Pic) != "" {
				cover = strings.TrimSpace(archive.Pic)
			}
			if _, ok := seen[bvid]; ok {
				continue
			}
			seen[bvid] = struct{}{}
			bvids = append(bvids, bvid)
			added++
			if len(bvids) > maxBilibiliExtendedParts {
				return "", "", nil, fmt.Errorf("bilibili series exceeds maximum part limit (%d)", maxBilibiliExtendedParts)
			}
		}
		if added == 0 || (result.Data.Page.Total > 0 && len(bvids) >= result.Data.Page.Total) {
			break
		}
	}

	if len(bvids) == 0 {
		return "", "", nil, fmt.Errorf("bilibili series has no videos")
	}
	return title, cover, bvids, nil
}

func (bd *BilibiliDownloader) fetchMediaListBVIDs(ctx context.Context, upID string) (title string, bvids []string, err error) {
	query := url.Values{}
	query.Set("mobi_app", "web")
	query.Set("type", "1")
	query.Set("biz_id", upID)
	query.Set("oid", "0")
	query.Set("otype", "2")
	query.Set("ps", "99")
	query.Set("direction", "false")
	query.Set("desc", "false")
	query.Set("sort_field", "1")
	query.Set("tid", "0")
	query.Set("with_current", "false")
	apiURL := "https://api.bilibili.com/x/v2/medialist/resource/list?" + query.Encode()

	body, err := bd.doAPIJSON(ctx, apiURL, strings.TrimSpace(bd.GetSessData()))
	if err != nil {
		return "", nil, err
	}

	var result struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			Upper struct {
				Name string `json:"name"`
			} `json:"upper"`
			MediaList []struct {
				BVID string `json:"bv_id"`
			} `json:"media_list"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return "", nil, err
	}
	if result.Code != 0 {
		return "", nil, &bilibiliAPIError{Code: result.Code, Message: result.Message}
	}

	seen := make(map[string]struct{}, len(result.Data.MediaList))
	for _, item := range result.Data.MediaList {
		bvid := strings.TrimSpace(item.BVID)
		if bvid == "" {
			continue
		}
		if _, ok := seen[bvid]; ok {
			continue
		}
		seen[bvid] = struct{}{}
		bvids = append(bvids, bvid)
	}
	if len(bvids) == 0 {
		return "", nil, fmt.Errorf("bilibili media list has no videos")
	}

	title = strings.TrimSpace(result.Data.Upper.Name)
	if title == "" {
		title = fmt.Sprintf("bilibili_list_%s", upID)
	}
	return title, bvids, nil
}

func (bd *BilibiliDownloader) buildPlaylistVideo(ctx context.Context, contentType, title, cover string, bvids []string, fetchCurrentStreams bool) (*BilibiliVideo, error) {
	type viewResult struct {
		video *BilibiliVideo
		err   error
	}

	results := make([]viewResult, len(bvids))
	sem := make(chan struct{}, playlistViewConcurrency)
	var wg sync.WaitGroup
	for idx, bvid := range bvids {
		idx := idx
		bvid := bvid
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			video, err := bd.GetVideoInfoWithParts(bvid)
			results[idx] = viewResult{video: video, err: err}
		}()
	}
	wg.Wait()

	parts := make([]BilibiliPart, 0, len(bvids))
	var firstErr error
	var author string

	for videoIndex, res := range results {
		if res.err != nil || res.video == nil {
			if firstErr == nil && res.err != nil {
				firstErr = res.err
			}
			logger.Debug("Skipping unavailable playlist video %s: %v", bvids[videoIndex], res.err)
			continue
		}
		item := res.video
		if author == "" && strings.TrimSpace(item.Author) != "" {
			author = strings.TrimSpace(item.Author)
		}
		if cover == "" && strings.TrimSpace(item.Cover) != "" {
			cover = strings.TrimSpace(item.Cover)
		}
		aid := int64(0)
		fmt.Sscanf(item.AV, "av%d", &aid)

		itemPages := item.Parts
		if len(itemPages) == 0 {
			continue
		}
		for pageIndex, p := range itemPages {
			partBV := selectString(p.BV, item.BV)
			if p.CID <= 0 || partBV == "" {
				continue
			}
			var partName string
			if len(itemPages) > 1 {
				partName = strings.TrimSpace(fmt.Sprintf("[%02d] %s P%d %s", videoIndex+1, item.Title, pageIndex+1, p.PartName))
			} else {
				partName = strings.TrimSpace(fmt.Sprintf("[%02d] %s", videoIndex+1, item.Title))
			}
			parts = append(parts, BilibiliPart{
				CID:      p.CID,
				Page:     len(parts) + 1,
				PartName: partName,
				Duration: p.Duration,
				BV:       partBV,
				AID:      firstNonZeroInt64(p.AID, aid),
				Cover:    selectString(p.Cover, item.Cover),
			})
			if len(parts) > maxBilibiliExtendedParts {
				return nil, fmt.Errorf("bilibili playlist exceeds maximum part limit (%d)", maxBilibiliExtendedParts)
			}
		}
	}

	if len(parts) == 0 {
		if firstErr != nil {
			return nil, firstErr
		}
		return nil, fmt.Errorf("bilibili playlist has no videos")
	}

	if author == "" {
		switch contentType {
		case ContentTypeCollection:
			author = "Bilibili 合集"
		case ContentTypeSeries:
			author = "Bilibili 系列"
		default:
			author = "Bilibili 播单"
		}
	}

	first := parts[0]
	video := &BilibiliVideo{
		BV:               first.BV,
		AV:               formatAID(first.AID),
		Title:            title,
		Cover:            selectString(cover, first.Cover),
		Author:           author,
		Duration:         first.Duration,
		Parts:            parts,
		Streams:          []BilibiliStream{},
		TotalEps:         len(parts),
		CurrentPartIndex: 0,
		ContentType:      contentType,
	}

	if fetchCurrentStreams {
		streams, err := bd.getStreamInfoContext(ctx, first.BV, first.CID, first.Duration)
		if err != nil {
			logger.Debug("Failed to get playlist preview streams for %s: %v", first.BV, err)
		} else {
			video.Streams = streams
			video.Parts[0].Streams = streams
		}
	}

	return video, nil
}

// ==================== Cheese / PUGV Courses ====================

type cheeseSeasonData struct {
	SeasonID flexibleInt64 `json:"season_id"`
	Title    string        `json:"title"`
	Subtitle string        `json:"subtitle"`
	Cover    string        `json:"cover"`
	UpInfo   struct {
		Uname string `json:"uname"`
	} `json:"up_info"`
	Brief struct {
		Content string `json:"content"`
	} `json:"brief"`
	Episodes []cheeseEpisode `json:"episodes"`
	Sections []struct {
		Title    string          `json:"title"`
		Episodes []cheeseEpisode `json:"episodes"`
	} `json:"sections"`
}

type cheeseEpisode struct {
	ID        flexibleInt64 `json:"id"`
	EpID      flexibleInt64 `json:"ep_id"`
	EpisodeID flexibleInt64 `json:"episode_id"`
	AID       flexibleInt64 `json:"aid"`
	CID       flexibleInt64 `json:"cid"`
	Title     string        `json:"title"`
	LongTitle string        `json:"long_title"`
	Duration  flexibleInt64 `json:"duration"`
	Cover     string        `json:"cover"`
	Label     string        `json:"label"`
	Badge     string        `json:"badge"`
}

// GetCheeseInfoByID fetches Bilibili Cheese (课堂/PUGV) course metadata by
// episode ID ("ep"), season ID ("season"), or logged-in paid list ("paid").
func (bd *BilibiliDownloader) GetCheeseInfoByID(kind, id string) (*BilibiliVideo, error) {
	return bd.getCheeseInfoByID(kind, id, true)
}

func (bd *BilibiliDownloader) getCheeseInfoByID(kind, id string, fetchCurrentStreams bool) (*BilibiliVideo, error) {
	ctx := context.Background()
	if kind == "paid" {
		return bd.resolvePaidCheese(ctx, fetchCurrentStreams)
	}
	if strings.TrimSpace(id) == "" {
		return nil, fmt.Errorf("empty cheese id")
	}

	season, err := bd.fetchCheeseSeason(ctx, kind, id)
	if err != nil {
		return nil, err
	}
	parts, err := extractCheeseParts(season)
	if err != nil {
		return nil, err
	}

	currentIndex := 0
	if kind == "ep" {
		if reqEP, parseErr := strconv.ParseInt(id, 10, 64); parseErr == nil && reqEP > 0 {
			for i, p := range parts {
				if p.EpID == reqEP {
					currentIndex = i
					break
				}
			}
		}
	}

	title := strings.TrimSpace(season.Title)
	if title == "" {
		title = fmt.Sprintf("cheese_%s", id)
	}
	author := strings.TrimSpace(season.UpInfo.Uname)
	if author == "" {
		author = "Bilibili 课堂"
	}
	desc := selectString(strings.TrimSpace(season.Subtitle), strings.TrimSpace(season.Brief.Content))

	return bd.buildCheeseVideo(ctx, title, author, strings.TrimSpace(season.Cover), desc, int(season.SeasonID), parts, currentIndex, fetchCurrentStreams)
}

func (bd *BilibiliDownloader) fetchCheeseSeason(ctx context.Context, kind, id string) (*cheeseSeasonData, error) {
	var endpoint string
	switch kind {
	case "ep":
		endpoint = "https://api.bilibili.com/pugv/view/web/season?ep_id=" + url.QueryEscape(id)
	case "season", "ss":
		endpoint = "https://api.bilibili.com/pugv/view/web/season/v2?season_id=" + url.QueryEscape(id)
	default:
		return nil, fmt.Errorf("unsupported cheese id kind: %s", kind)
	}

	season, err := bd.fetchCheeseSeasonURL(ctx, endpoint)
	if err != nil && (kind == "season" || kind == "ss") {
		var apiErr *bilibiliAPIError
		if !isAuthAPIError(err, &apiErr) {
			fallbackURL := "https://api.bilibili.com/pugv/view/web/season?season_id=" + url.QueryEscape(id)
			if fallbackSeason, fallbackErr := bd.fetchCheeseSeasonURL(ctx, fallbackURL); fallbackErr == nil {
				return fallbackSeason, nil
			}
		}
	}
	return season, err
}

func isAuthAPIError(err error, target **bilibiliAPIError) bool {
	if err == nil {
		return false
	}
	var apiErr *bilibiliAPIError
	if errors.As(err, &apiErr) {
		if target != nil {
			*target = apiErr
		}
		return apiErr.Code == -101 || apiErr.Code == -10403 || apiErr.Code == -403
	}
	return false
}

func (bd *BilibiliDownloader) fetchCheeseSeasonURL(ctx context.Context, apiURL string) (*cheeseSeasonData, error) {
	body, err := bd.doAPIJSON(ctx, apiURL, strings.TrimSpace(bd.GetSessData()))
	if err != nil {
		return nil, err
	}
	var result struct {
		Code    int              `json:"code"`
		Message string           `json:"message"`
		Data    cheeseSeasonData `json:"data"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, err
	}
	if result.Code != 0 {
		return nil, &bilibiliAPIError{Code: result.Code, Message: result.Message}
	}
	return &result.Data, nil
}

func (bd *BilibiliDownloader) resolvePaidCheese(ctx context.Context, fetchCurrentStreams bool) (*BilibiliVideo, error) {
	type paidCourse struct {
		id    string
		title string
		cover string
	}
	var courses []paidCourse
	seen := make(map[string]struct{})
	sessData := strings.TrimSpace(bd.GetSessData())

	for page := 1; page <= 500; page++ {
		query := url.Values{}
		query.Set("ps", "10")
		query.Set("pn", strconv.Itoa(page))
		apiURL := "https://api.bilibili.com/pugv/pay/web/my/paid?" + query.Encode()

		body, err := bd.doAPIJSON(ctx, apiURL, sessData)
		if err != nil {
			if page == 1 {
				return nil, err
			}
			break
		}
		var result struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
			Data    struct {
				Data []struct {
					ID       flexibleInt64 `json:"id"`
					SeasonID flexibleInt64 `json:"season_id"`
					Title    string        `json:"title"`
					Cover    string        `json:"cover"`
				} `json:"data"`
				List []struct {
					ID       flexibleInt64 `json:"id"`
					SeasonID flexibleInt64 `json:"season_id"`
					Title    string        `json:"title"`
					Cover    string        `json:"cover"`
				} `json:"list"`
				Page struct {
					Total int `json:"total"`
				} `json:"page"`
				Total int `json:"total"`
			} `json:"data"`
		}
		if err := json.Unmarshal(body, &result); err != nil {
			if page == 1 {
				return nil, err
			}
			break
		}
		if result.Code != 0 {
			if page == 1 {
				return nil, &bilibiliAPIError{Code: result.Code, Message: result.Message}
			}
			break
		}

		itemsCount := len(result.Data.Data) + len(result.Data.List)
		if itemsCount == 0 {
			break
		}
		added := 0
		appendCourse := func(rawID, rawSeasonID int64, rawTitle, rawCover string) {
			courseIDVal := firstNonZeroInt64(rawID, rawSeasonID)
			if courseIDVal <= 0 {
				return
			}
			courseID := strconv.FormatInt(courseIDVal, 10)
			if _, ok := seen[courseID]; ok {
				return
			}
			seen[courseID] = struct{}{}
			t := strings.TrimSpace(rawTitle)
			if t == "" {
				t = "course_" + courseID
			}
			courses = append(courses, paidCourse{id: courseID, title: t, cover: strings.TrimSpace(rawCover)})
			added++
		}
		for _, item := range result.Data.Data {
			appendCourse(int64(item.ID), int64(item.SeasonID), item.Title, item.Cover)
		}
		for _, item := range result.Data.List {
			appendCourse(int64(item.ID), int64(item.SeasonID), item.Title, item.Cover)
		}

		total := firstNonZeroInt(result.Data.Page.Total, result.Data.Total)
		if added == 0 || (total > 0 && len(courses) >= total) {
			break
		}
	}

	if len(courses) == 0 {
		return nil, &bilibiliAPIError{Code: -101, Message: "bilibili cheese paid list is empty or requires login"}
	}

	var allParts []BilibiliPart
	var cover string
	for _, course := range courses {
		if cover == "" && course.cover != "" {
			cover = course.cover
		}
		season, err := bd.fetchCheeseSeason(ctx, "season", course.id)
		if err != nil {
			logger.Debug("Skipping cheese course %s: %v", course.id, err)
			continue
		}
		if cover == "" && strings.TrimSpace(season.Cover) != "" {
			cover = strings.TrimSpace(season.Cover)
		}
		parts, err := extractCheeseParts(season)
		if err != nil {
			continue
		}
		for _, p := range parts {
			p.Page = len(allParts) + 1
			p.PartName = fmt.Sprintf("%s -- %s", course.title, p.PartName)
			allParts = append(allParts, p)
			if len(allParts) > maxBilibiliExtendedParts {
				return nil, fmt.Errorf("bilibili cheese courses exceed maximum part limit (%d)", maxBilibiliExtendedParts)
			}
		}
	}

	if len(allParts) == 0 {
		return nil, fmt.Errorf("bilibili cheese paid courses have no episodes")
	}

	return bd.buildCheeseVideo(ctx, "Bilibili 已购课程", "Bilibili 课堂", cover, "", 0, allParts, 0, fetchCurrentStreams)
}

func extractCheeseParts(season *cheeseSeasonData) ([]BilibiliPart, error) {
	type taggedEpisode struct {
		section string
		ep      cheeseEpisode
	}
	var raw []taggedEpisode
	for _, ep := range season.Episodes {
		raw = append(raw, taggedEpisode{ep: ep})
	}
	for _, section := range season.Sections {
		secTitle := strings.TrimSpace(section.Title)
		for _, ep := range section.Episodes {
			raw = append(raw, taggedEpisode{section: secTitle, ep: ep})
		}
	}

	seen := make(map[int64]struct{}, len(raw))
	parts := make([]BilibiliPart, 0, len(raw))
	for _, entry := range raw {
		epID := firstNonZeroInt64(int64(entry.ep.ID), int64(entry.ep.EpID), int64(entry.ep.EpisodeID))
		if epID <= 0 {
			continue
		}
		if _, ok := seen[epID]; ok {
			continue
		}
		seen[epID] = struct{}{}

		title := selectString(strings.TrimSpace(entry.ep.Title), strings.TrimSpace(entry.ep.LongTitle), fmt.Sprintf("episode_%d", epID))
		if entry.section != "" {
			title = fmt.Sprintf("%s -- %s", entry.section, title)
		}
		parts = append(parts, BilibiliPart{
			CID:      int64(entry.ep.CID),
			Page:     len(parts) + 1,
			PartName: title,
			Duration: int(entry.ep.Duration),
			AID:      int64(entry.ep.AID),
			EpID:     epID,
			Badge:    selectString(strings.TrimSpace(entry.ep.Label), strings.TrimSpace(entry.ep.Badge)),
			Cover:    strings.TrimSpace(entry.ep.Cover),
		})
		if len(parts) > maxBilibiliExtendedParts {
			return nil, fmt.Errorf("bilibili cheese season exceeds maximum part limit (%d)", maxBilibiliExtendedParts)
		}
	}
	if len(parts) == 0 {
		return nil, fmt.Errorf("bilibili cheese season has no episodes")
	}
	return parts, nil
}

func (bd *BilibiliDownloader) buildCheeseVideo(ctx context.Context, title, author, cover, desc string, seasonID int, parts []BilibiliPart, currentIndex int, fetchCurrentStreams bool) (*BilibiliVideo, error) {
	if len(parts) == 0 {
		return nil, fmt.Errorf("bilibili cheese has no episodes")
	}
	currentIndex = clampPartIndex(currentIndex, len(parts))
	current := parts[currentIndex]

	video := &BilibiliVideo{
		AV:               formatAID(current.AID),
		Title:            title,
		Cover:            selectString(cover, current.Cover),
		Author:           author,
		Duration:         current.Duration,
		Desc:             desc,
		Parts:            parts,
		Streams:          []BilibiliStream{},
		SeasonID:         seasonID,
		EpID:             current.EpID,
		Badge:            current.Badge,
		TotalEps:         len(parts),
		CurrentPartIndex: currentIndex,
		ContentType:      ContentTypeCheese,
	}

	if fetchCurrentStreams && current.EpID > 0 {
		streams, err := bd.getCheeseStreamInfoContext(ctx, current.EpID, current.Duration)
		if err != nil {
			logger.Debug("Failed to get cheese streams for ep %d: %v", current.EpID, err)
		} else {
			video.Streams = streams
			video.Parts[currentIndex].Streams = streams
		}
	}

	return video, nil
}

func (bd *BilibiliDownloader) getCheeseStreamInfoContext(ctx context.Context, epID int64, duration int) ([]BilibiliStream, error) {
	query := url.Values{}
	query.Set("fnval", "16")
	query.Set("fourk", "1")
	query.Set("ep_id", strconv.FormatInt(epID, 10))
	apiURL := "https://api.bilibili.com/pugv/player/web/playurl?" + query.Encode()

	body, err := bd.doAPIJSON(ctx, apiURL, strings.TrimSpace(bd.GetSessData()))
	if err != nil {
		return nil, err
	}

	var result struct {
		Code    int         `json:"code"`
		Message string      `json:"message"`
		Data    playURLData `json:"data"`
		Result  playURLData `json:"result"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, err
	}
	if result.Code != 0 {
		return nil, &bilibiliAPIError{Code: result.Code, Message: result.Message}
	}

	data := result.Data
	if len(data.Dash.Video) == 0 && len(result.Result.Dash.Video) > 0 {
		data = result.Result
	}
	if len(data.Dash.Video) == 0 {
		return nil, &bilibiliAPIError{Code: -101, Message: "no playable cheese DASH streams; login or course purchase may be required"}
	}

	streams := streamsFromPlayURLData(data, duration)
	if len(streams) == 0 {
		return nil, fmt.Errorf("no usable cheese streams found")
	}
	return streams, nil
}

// ==================== Gongfang (工坊订单素材) ====================

// GetGongfangInfo fetches Bilibili Gongfang order metadata and downloadable file
// entries without storing short-lived signed file URLs (which are refreshed by
// the adapter at execution time).
func (bd *BilibiliDownloader) GetGongfangInfo(orderID string) (*BilibiliVideo, error) {
	orderID = strings.TrimSpace(orderID)
	if orderID == "" {
		return nil, fmt.Errorf("empty gongfang order id")
	}

	ctx := context.Background()
	sessData := strings.TrimSpace(bd.GetSessData())
	title := bd.fetchGongfangTitle(ctx, orderID, sessData)

	detailURL := "https://mall.bilibili.com/mall-c/ship/orderdetails/query"
	body, err := bd.doAPIJSONPost(ctx, detailURL, map[string]string{"orderId": orderID}, sessData)
	if err != nil {
		return nil, err
	}

	var detail struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			ShipOrderDetails []struct {
				ShipOrderDetailsID flexibleString `json:"shipOrderDetailsId"`
				FileContentType    string         `json:"fileContentType"`
				FileName           string         `json:"fileName"`
			} `json:"shipOrderDetails"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &detail); err != nil {
		return nil, err
	}
	if detail.Code != 0 {
		return nil, &bilibiliAPIError{Code: detail.Code, Message: detail.Message}
	}

	parts := make([]BilibiliPart, 0, len(detail.Data.ShipOrderDetails))
	for _, item := range detail.Data.ShipOrderDetails {
		fileID := strings.TrimSpace(string(item.ShipOrderDetailsID))
		contentType := strings.TrimSpace(item.FileContentType)
		if fileID == "" || contentType == "" {
			continue
		}
		ext := normalizeGongfangExt(contentType, "")
		fileName := strings.TrimSpace(item.FileName)
		if fileName == "" {
			fileName = fileID
		}
		parts = append(parts, BilibiliPart{
			Page:     len(parts) + 1,
			PartName: fileName,
			FileID:   fileID,
			FileExt:  ext,
			Badge:    strings.ToUpper(ext),
		})
	}

	if len(parts) == 0 {
		return nil, &bilibiliAPIError{Code: -101, Message: "bilibili gongfang has no downloadable files; login may be required"}
	}

	return &BilibiliVideo{
		Title:            title,
		Author:           "Bilibili 工坊",
		Parts:            parts,
		Streams:          []BilibiliStream{},
		TotalEps:         len(parts),
		CurrentPartIndex: 0,
		ContentType:      ContentTypeGongfang,
		OrderID:          orderID,
	}, nil
}

func (bd *BilibiliDownloader) fetchGongfangTitle(ctx context.Context, orderID, sessData string) string {
	fallback := fmt.Sprintf("gongfang_%s", orderID)
	detailURL := "https://mall.bilibili.com/mall-c/order/detail?orderId=" + url.QueryEscape(orderID)
	html, err := bd.doText(ctx, detailURL, sessData)
	if err != nil {
		return fallback
	}
	matches := gongfangItemsNameRegex.FindStringSubmatch(html)
	if len(matches) < 2 {
		return fallback
	}
	var decoded string
	if err := json.Unmarshal([]byte(`"`+matches[1]+`"`), &decoded); err != nil {
		return fallback
	}
	decoded = strings.TrimSpace(decoded)
	if decoded == "" {
		return fallback
	}
	return decoded
}

func (bd *BilibiliDownloader) queryGongfangDownloadURL(ctx context.Context, orderID, fileID string) (string, error) {
	apiURL := "https://mall.bilibili.com/mall-c/ship/orderdetails/querydownloadurl"
	body, err := bd.doAPIJSONPost(ctx, apiURL, map[string]string{
		"orderId":            orderID,
		"shipOrderDetailsId": fileID,
	}, strings.TrimSpace(bd.GetSessData()))
	if err != nil {
		return "", err
	}

	var result struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return "", err
	}
	if result.Code != 0 {
		return "", &bilibiliAPIError{Code: result.Code, Message: result.Message}
	}

	var direct string
	if json.Unmarshal(result.Data, &direct) == nil && strings.TrimSpace(direct) != "" {
		return strings.TrimSpace(direct), nil
	}
	var obj struct {
		URL string `json:"url"`
	}
	if json.Unmarshal(result.Data, &obj) == nil && strings.TrimSpace(obj.URL) != "" {
		return strings.TrimSpace(obj.URL), nil
	}
	return "", fmt.Errorf("gongfang download URL missing for file %s", fileID)
}

func gongfangArchiveEntryName(index int, part BilibiliPart, resolvedURL string) string {
	ext := normalizeGongfangExt(part.FileExt, resolvedURL)
	stem := stripGongfangExtension(part.PartName, ext)
	fallback := selectString(part.FileID, fmt.Sprintf("file_%d", index+1))
	return fmt.Sprintf("%02d_%s.%s", index+1, safeGongfangStem(stem, fallback), ext)
}

// NormalizeGongfangExtension returns a safe lowercase file extension for a
// Gongfang part (defaulting to "bin" when unavailable).
func NormalizeGongfangExtension(contentType string) string {
	return normalizeGongfangExt(contentType, "")
}

func normalizeGongfangExt(contentType, rawURL string) string {
	normalized := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(contentType), "."))
	if isSafeExt(normalized) {
		return normalized
	}
	if u, err := url.Parse(rawURL); err == nil {
		ext := strings.ToLower(strings.TrimPrefix(path.Ext(u.Path), "."))
		if isSafeExt(ext) {
			return ext
		}
	}
	return "bin"
}

func isSafeExt(ext string) bool {
	if ext == "" || len(ext) > 8 {
		return false
	}
	for _, r := range ext {
		if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')) {
			return false
		}
	}
	return true
}

func stripGongfangExtension(name, ext string) string {
	name = strings.TrimSpace(name)
	suffix := "." + strings.ToLower(strings.TrimPrefix(strings.TrimSpace(ext), "."))
	if len(suffix) > 1 && strings.HasSuffix(strings.ToLower(name), suffix) {
		return strings.TrimSpace(name[:len(name)-len(suffix)])
	}
	return name
}

func safeGongfangStem(value, fallback string) string {
	clean := sanitizeGongfangComponent(value)
	if clean != "" {
		return clean
	}
	if safeFallback := sanitizeGongfangComponent(fallback); safeFallback != "" {
		return safeFallback
	}
	return "file"
}

func sanitizeGongfangComponent(value string) string {
	var b strings.Builder
	prevSpace := false
	count := 0
	for _, r := range value {
		var rep rune
		switch {
		case unicode.IsControl(r) || strings.ContainsRune(`<>:"/\|?*`, r):
			rep = '_'
		case unicode.IsSpace(r):
			rep = ' '
		default:
			rep = r
		}
		if rep == ' ' {
			if prevSpace {
				continue
			}
			prevSpace = true
		} else {
			prevSpace = false
		}
		b.WriteRune(rep)
		count++
		if count >= 120 {
			break
		}
	}
	out := strings.Trim(strings.TrimSpace(b.String()), " .")
	if out == "" || out == "." || out == ".." {
		return ""
	}
	return out
}

// ==================== Helpers ====================

func firstNonZeroInt(values ...int) int {
	for _, v := range values {
		if v > 0 {
			return v
		}
	}
	return 0
}

// flexibleInt64 unmarshals either a JSON number or a quoted numeric string.
type flexibleInt64 int64

func (f *flexibleInt64) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*f = 0
		return nil
	}
	if len(trimmed) >= 2 && trimmed[0] == '"' && trimmed[len(trimmed)-1] == '"' {
		var s string
		if err := json.Unmarshal(data, &s); err != nil {
			return err
		}
		s = strings.TrimSpace(s)
		if s == "" {
			*f = 0
			return nil
		}
		v, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			*f = 0
			return nil
		}
		*f = flexibleInt64(v)
		return nil
	}
	var v int64
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	*f = flexibleInt64(v)
	return nil
}

// flexibleString unmarshals either a JSON string or a JSON number into a string.
type flexibleString string

func (f *flexibleString) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*f = ""
		return nil
	}
	if len(trimmed) >= 2 && trimmed[0] == '"' && trimmed[len(trimmed)-1] == '"' {
		var s string
		if err := json.Unmarshal(data, &s); err != nil {
			return err
		}
		*f = flexibleString(s)
		return nil
	}
	*f = flexibleString(trimmed)
	return nil
}

package fetch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const (
	multipartWorkers  = 4
	maxMultipartParts = 10000
)

type multipartIdentity struct {
	total     int64
	validator ResourceValidator
	firstByte byte
}

type multipartPart struct {
	index       int
	start       int64
	end         int64
	path        string
	partialPath string
	existing    int64
	completed   bool
}

// downloadMultipartOnce performs a range probe, downloads disjoint ranges,
// validates every range against one resource identity, and only then assembles
// the caller-owned temporary artifact. When ResumePolicy.Enabled is set,
// completed and flushed partial chunks are preserved across pause/network
// interruptions and resumed only when sidecar identity, validator, total size,
// and part geometry all match.
func (c *Client) downloadMultipartOnce(
	ctx context.Context,
	rawURL string,
	allURLs []string,
	request Request,
	destination resolvedDestination,
	progress ProgressReporter,
) (Result, error) {
	policy := request.MultipartPolicy
	if expected, expectedKnown := expectedSize(request); expectedKnown {
		if expected <= policy.PartSize || (policy.Threshold > 0 && expected < policy.Threshold) {
			return c.downloadOnce(ctx, rawURL, allURLs, request, destination, progress)
		}
	}
	if request.ResumePolicy.Enabled {
		if info, statErr := os.Stat(destination.temporaryPath); statErr == nil && info.Size() > 0 {
			if state, loadErr := c.sidecars.Load(destination.statePath); loadErr == nil &&
				state.MultipartPartSize == 0 &&
				resumeStateMatchesRequest(state, request, allURLs) &&
				ifRangeValue(state) != "" {
				return c.downloadOnce(ctx, rawURL, allURLs, request, destination, progress)
			}
		}
	}

	identity, supported, fallbackResult, usedFallback, err := c.probeMultipartIdentity(ctx, rawURL, request, destination, progress)
	if err != nil {
		return Result{}, err
	}
	if usedFallback {
		return fallbackResult, nil
	}
	if !supported || identity.total <= policy.PartSize || (policy.Threshold > 0 && identity.total < policy.Threshold) || multipartPartCount(identity.total, policy.PartSize) > maxMultipartParts {
		return c.downloadOnce(ctx, rawURL, allURLs, request, destination, progress)
	}

	if request.ResumePolicy.Enabled {
		result, completed, completeErr := c.tryCompleteAssembledMultipart(rawURL, allURLs, request, destination, identity, progress)
		if completeErr != nil {
			return Result{}, completeErr
		}
		if completed {
			return result, nil
		}
	}

	partsDir := destination.temporaryPath + ".multipart"
	parts := buildMultipartParts(identity.total, policy.PartSize, partsDir)
	resuming, initialDownloaded, err := c.prepareMultipartResume(rawURL, allURLs, request, destination, identity, policy, partsDir, parts, progress)
	if err != nil {
		return Result{}, err
	}

	cleanupOnFailure := func(runErr error) {
		if !shouldPreserveMultipartOnError(request.ResumePolicy, runErr) {
			_ = os.RemoveAll(partsDir)
			if isIntegrityError(runErr) || !request.ResumePolicy.Enabled || isRangeUnsupportedError(runErr) {
				_ = c.resetResumeFiles(destination)
			}
		}
	}

	if err := c.fetchMultipartParts(ctx, rawURL, request, identity, parts, initialDownloaded, progress); err != nil {
		cleanupOnFailure(err)
		if shouldSafeRestart(err, request.ResumePolicy) {
			return c.downloadOnce(ctx, rawURL, allURLs, request, destination, progress)
		}
		return Result{}, err
	}
	if err := ctx.Err(); err != nil {
		return Result{}, classifyDoError(ctx, rawURL, err)
	}
	if err := assembleMultipart(ctx, destination.temporaryPath, parts, identity.total); err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return Result{}, classifyDoError(ctx, rawURL, err)
		}
		cleanupOnFailure(err)
		return Result{}, &Error{Kind: ErrorDestination, URL: rawURL, Err: err}
	}
	// Once assembleMultipart atomically replaces destination.temporaryPath,
	// removing the staging directory is best-effort so transient AV/indexer
	// locks on Windows never turn a completed transfer into a failure.
	_ = os.RemoveAll(partsDir)
	return c.verifyCompleted(rawURL, request, destination, identity.total, identity.total, resuming && initialDownloaded > 0, identity.validator)
}

func (c *Client) tryCompleteAssembledMultipart(
	rawURL string,
	allURLs []string,
	request Request,
	destination resolvedDestination,
	identity multipartIdentity,
	progress ProgressReporter,
) (Result, bool, error) {
	info, err := os.Stat(destination.temporaryPath)
	if err != nil || !info.Mode().IsRegular() || info.Size() != identity.total {
		return Result{}, false, nil
	}
	state, err := c.sidecars.Load(destination.statePath)
	if err != nil ||
		!resumeStateMatchesRequest(state, request, allURLs) ||
		!state.TotalKnown || state.Total != identity.total ||
		!validatorMatchesState(state, identity.validator) {
		return Result{}, false, nil
	}
	if err := verifyFileByteAt(destination.temporaryPath, 0, identity.firstByte); err != nil {
		return Result{}, false, nil
	}
	_ = os.RemoveAll(destination.temporaryPath + ".multipart")
	if progress != nil {
		progress(Progress{Downloaded: identity.total, Total: identity.total, Kind: ProgressUpdate})
	}
	result, verifyErr := c.verifyCompleted(rawURL, request, destination, identity.total, identity.total, true, identity.validator)
	if verifyErr != nil {
		return Result{}, false, verifyErr
	}
	return result, true, nil
}

func (c *Client) prepareMultipartResume(
	rawURL string,
	allURLs []string,
	request Request,
	destination resolvedDestination,
	identity multipartIdentity,
	policy MultipartPolicy,
	partsDir string,
	parts []multipartPart,
	progress ProgressReporter,
) (bool, int64, error) {
	state := resumeState{
		Version:           resumeStateVersion,
		ResourceKey:       strings.TrimSpace(request.Identity.Key),
		SelectedURL:       rawURL,
		ETag:              identity.validator.ETag,
		LastModified:      identity.validator.LastModified,
		Total:             identity.total,
		TotalKnown:        true,
		ExpectedSHA256:    requestSHA256(request),
		MultipartPartSize: policy.PartSize,
	}

	canResume := false
	if request.ResumePolicy.Enabled {
		existingState, loadErr := c.sidecars.Load(destination.statePath)
		dirInfo, statErr := os.Stat(partsDir)
		if loadErr == nil &&
			statErr == nil &&
			dirInfo.IsDir() &&
			resumeStateMatchesRequest(existingState, request, allURLs) &&
			existingState.TotalKnown &&
			existingState.Total == identity.total &&
			existingState.MultipartPartSize == policy.PartSize &&
			validatorMatchesState(existingState, identity.validator) {
			canResume = true
		}
	}

	if canResume {
		if err := c.sidecars.Save(destination.statePath, state); err != nil {
			return false, 0, &Error{Kind: ErrorResumeState, URL: rawURL, Err: err}
		}
		if err := os.Remove(destination.temporaryPath); err != nil && !os.IsNotExist(err) {
			return false, 0, &Error{Kind: ErrorDestination, URL: rawURL, Err: err}
		}
		initialDownloaded := reconcileMultipartParts(partsDir, parts)
		return true, initialDownloaded, nil
	}

	if err := c.resetResumeFiles(destination); err != nil {
		return false, 0, &Error{Kind: ErrorResumeState, URL: rawURL, Err: err}
	}
	reportReset(progress, identity.total)
	if err := c.sidecars.Save(destination.statePath, state); err != nil {
		return false, 0, &Error{Kind: ErrorResumeState, URL: rawURL, Err: err}
	}
	if err := os.MkdirAll(partsDir, 0o700); err != nil {
		return false, 0, &Error{Kind: ErrorDestination, URL: rawURL, Err: err}
	}
	return false, 0, nil
}

func reconcileMultipartParts(partsDir string, parts []multipartPart) int64 {
	allowedNames := make(map[string]struct{}, len(parts)*2)
	var initialDownloaded int64
	for i := range parts {
		part := &parts[i]
		expected := part.end - part.start + 1
		allowedNames[filepath.Base(part.path)] = struct{}{}
		allowedNames[filepath.Base(part.partialPath)] = struct{}{}

		if info, err := os.Stat(part.path); err == nil {
			if info.Mode().IsRegular() && info.Size() == expected {
				part.completed = true
				initialDownloaded += expected
				_ = os.Remove(part.partialPath)
				continue
			}
			_ = os.Remove(part.path)
		}
		if info, err := os.Stat(part.partialPath); err == nil {
			if info.Mode().IsRegular() {
				size := info.Size()
				if size == expected {
					if replaceErr := atomicReplace(part.partialPath, part.path); replaceErr == nil {
						part.completed = true
						initialDownloaded += expected
						continue
					}
				} else if size > 0 && size < expected {
					part.existing = size
					initialDownloaded += size
					continue
				}
			}
			_ = os.Remove(part.partialPath)
		}
	}
	if entries, err := os.ReadDir(partsDir); err == nil {
		for _, entry := range entries {
			if _, ok := allowedNames[entry.Name()]; !ok {
				_ = os.RemoveAll(filepath.Join(partsDir, entry.Name()))
			}
		}
	}
	return initialDownloaded
}

func shouldPreserveMultipartOnError(policy ResumePolicy, err error) bool {
	if !policy.Enabled || err == nil {
		return false
	}
	if isIntegrityError(err) {
		return false
	}
	var fetchErr *Error
	if errors.As(err, &fetchErr) {
		switch fetchErr.Kind {
		case ErrorRangeUnsupported, ErrorSizeLimit, ErrorResumeState:
			return false
		}
	}
	return true
}

func (c *Client) probeMultipartIdentity(ctx context.Context, rawURL string, request Request, destination resolvedDestination, progress ProgressReporter) (multipartIdentity, bool, Result, bool, error) {
	requestContext, watchdog := withNoProgressWatchdog(ctx, effectiveNoProgressTimeout(request.NoProgressTimeout))
	defer watchdog.Stop()
	req, err := http.NewRequestWithContext(requestContext, http.MethodGet, rawURL, nil)
	if err != nil {
		return multipartIdentity{}, false, Result{}, false, err
	}
	applyTransferHeaders(req, request.Headers)
	req.Header.Set("Range", "bytes=0-0")
	resp, err := c.doer.Do(req)
	if err != nil {
		return multipartIdentity{}, false, Result{}, false, classifyDoError(requestContext, rawURL, err)
	}
	watchdog.Touch()
	resp.Body = &activityReadCloser{ReadCloser: resp.Body, touch: watchdog.Touch}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		// Server ignored Range and already began streaming the full entity.
		// Consume it directly in one HTTP request unless RequireRange forbids
		// discarding an existing resumable partial.
		if info, statErr := os.Stat(destination.temporaryPath); statErr == nil && info.Size() > 0 && request.ResumePolicy.Enabled {
			if request.ResumePolicy.RequireRange || !request.ResumePolicy.RestartWhenRangeIgnored {
				return multipartIdentity{}, false, Result{}, false, &Error{Kind: ErrorRangeUnsupported, URL: rawURL, StatusCode: resp.StatusCode}
			}
			if resetErr := c.resetResumeFiles(destination); resetErr != nil {
				return multipartIdentity{}, false, Result{}, false, &Error{Kind: ErrorResumeState, URL: rawURL, Err: resetErr}
			}
			reportReset(progress, expectedSizeValue(request))
		}
		result, writeErr := c.writeFullResponse(requestContext, rawURL, request, destination, resp, progress)
		return multipartIdentity{}, false, result, writeErr == nil, writeErr
	}
	if resp.StatusCode == http.StatusRequestedRangeNotSatisfiable {
		return multipartIdentity{}, false, Result{}, false, nil
	}
	if (resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusNotImplemented) &&
		!request.ResumePolicy.RequireRange && request.ResumePolicy.RestartWhenRangeIgnored {
		return multipartIdentity{}, false, Result{}, false, nil
	}
	if resp.StatusCode != http.StatusPartialContent {
		return multipartIdentity{}, false, Result{}, false, &Error{Kind: ErrorStatusCode, URL: rawURL, StatusCode: resp.StatusCode}
	}
	rawRange := strings.TrimSpace(resp.Header.Get("Content-Range"))
	if strings.EqualFold(rawRange, "bytes 0-0/*") {
		return multipartIdentity{}, false, Result{}, false, nil
	}
	contentRange, err := parseContentRange(rawRange)
	if err != nil || contentRange.unsatisfied || !contentRange.totalKnown || contentRange.start != 0 || contentRange.end != 0 {
		if err == nil {
			err = errors.New("multipart probe returned an invalid byte range")
		}
		return multipartIdentity{}, false, Result{}, false, &Error{Kind: ErrorIntegrity, URL: rawURL, StatusCode: resp.StatusCode, Err: err}
	}
	probeBody, err := io.ReadAll(io.LimitReader(resp.Body, 2))
	if err != nil {
		if contextErr := transferContextError(requestContext); contextErr != nil {
			return multipartIdentity{}, false, Result{}, false, addErrorURL(contextErr, rawURL)
		}
		return multipartIdentity{}, false, Result{}, false, &Error{Kind: ErrorNetwork, URL: rawURL, Err: err}
	}
	if len(probeBody) != 1 {
		return multipartIdentity{}, false, Result{}, false, &Error{Kind: ErrorIntegrity, URL: rawURL, Err: fmt.Errorf("multipart probe body length=%d expected=1", len(probeBody))}
	}
	validator := responseValidator(resp)
	if err := validateExpectedValidator(request.Identity, validator); err != nil {
		return multipartIdentity{}, false, Result{}, false, &Error{Kind: ErrorIdentityMismatch, URL: rawURL, Err: err}
	}
	if validator.ETag == "" && validator.LastModified == "" {
		// Without a response validator separate requests cannot be proven to
		// belong to one entity. The sequential path remains safe.
		return multipartIdentity{}, false, Result{}, false, nil
	}
	expected, expectedKnown := expectedSize(request)
	if expectedKnown && expected != contentRange.total {
		return multipartIdentity{}, false, Result{}, false, &Error{Kind: ErrorIdentityMismatch, URL: rawURL, Err: fmt.Errorf("multipart total=%d expected=%d", contentRange.total, expected)}
	}
	if request.MaxBytes > 0 && contentRange.total > request.MaxBytes {
		return multipartIdentity{}, false, Result{}, false, &Error{Kind: ErrorSizeLimit, URL: rawURL, Err: fmt.Errorf("total=%d limit=%d", contentRange.total, request.MaxBytes)}
	}
	return multipartIdentity{total: contentRange.total, validator: validator, firstByte: probeBody[0]}, true, Result{}, false, nil
}

func multipartPartCount(total, partSize int64) int64 {
	if total <= 0 || partSize <= 0 {
		return 0
	}
	count := total / partSize
	if total%partSize != 0 {
		count++
	}
	return count
}

func isRangeUnsupportedError(err error) bool {
	var fetchErr *Error
	return errors.As(err, &fetchErr) && fetchErr.Kind == ErrorRangeUnsupported
}

func buildMultipartParts(total, partSize int64, dir string) []multipartPart {
	count := int(multipartPartCount(total, partSize))
	parts := make([]multipartPart, 0, count)
	for start, index := int64(0), 0; start < total; index++ {
		remaining := total - start
		chunkLen := partSize
		if remaining < chunkLen {
			chunkLen = remaining
		}
		end := start + chunkLen - 1
		partPath := filepath.Join(dir, fmt.Sprintf("part-%06d", index))
		parts = append(parts, multipartPart{
			index:       index,
			start:       start,
			end:         end,
			path:        partPath,
			partialPath: partPath + ".partial",
		})
		if end >= total-1 {
			break
		}
		start = end + 1
	}
	return parts
}

func (c *Client) fetchMultipartParts(
	ctx context.Context,
	rawURL string,
	request Request,
	identity multipartIdentity,
	parts []multipartPart,
	initialDownloaded int64,
	progress ProgressReporter,
) error {
	if initialDownloaded > 0 && progress != nil {
		progress(Progress{Downloaded: initialDownloaded, Total: identity.total, Kind: ProgressUpdate})
	}
	pending := make([]multipartPart, 0, len(parts))
	for _, part := range parts {
		if !part.completed {
			pending = append(pending, part)
		}
	}
	if len(pending) == 0 {
		if initialDownloaded != identity.total {
			return &Error{Kind: ErrorIntegrity, URL: rawURL, Err: fmt.Errorf("multipart downloaded=%d total=%d", initialDownloaded, identity.total)}
		}
		return nil
	}

	workerContext, cancel := context.WithCancel(ctx)
	defer cancel()
	jobs := make(chan multipartPart)
	errCh := make(chan error, 1)
	workerCount := min(multipartWorkers, len(pending))
	var workers sync.WaitGroup
	var progressMu sync.Mutex
	downloaded := initialDownloaded

	reportPartProgress := func(partDownloaded *int64, current int64) {
		progressMu.Lock()
		delta := current - *partDownloaded
		if delta > 0 {
			*partDownloaded = current
			downloaded += delta
			if progress != nil {
				progress(Progress{Downloaded: downloaded, Total: identity.total, Kind: ProgressUpdate})
			}
		}
		progressMu.Unlock()
	}

	worker := func() {
		defer workers.Done()
		for part := range jobs {
			if workerContext.Err() != nil {
				return
			}
			partDownloaded := part.existing
			err := c.fetchMultipartPart(workerContext, rawURL, request, identity, part, func(current int64) {
				reportPartProgress(&partDownloaded, current)
			})
			if err != nil {
				select {
				case errCh <- err:
				default:
				}
				cancel()
				return
			}
		}
	}

	workers.Add(workerCount)
	for range workerCount {
		go worker()
	}
	for _, part := range pending {
		select {
		case jobs <- part:
		case <-workerContext.Done():
			break
		}
		if workerContext.Err() != nil {
			break
		}
	}
	close(jobs)
	workers.Wait()
	select {
	case err := <-errCh:
		return err
	default:
	}
	if err := ctx.Err(); err != nil {
		return classifyDoError(ctx, rawURL, err)
	}
	if downloaded != identity.total {
		return &Error{Kind: ErrorIntegrity, URL: rawURL, Err: fmt.Errorf("multipart downloaded=%d total=%d", downloaded, identity.total)}
	}
	return nil
}

func (c *Client) fetchMultipartPart(
	ctx context.Context,
	rawURL string,
	request Request,
	identity multipartIdentity,
	part multipartPart,
	progress func(int64),
) error {
	rangeStart := part.start + part.existing
	expectedRemaining := part.end - rangeStart + 1
	if expectedRemaining <= 0 {
		return &Error{Kind: ErrorIntegrity, URL: rawURL, Err: fmt.Errorf("multipart part %d invalid remaining length=%d", part.index, expectedRemaining)}
	}

	requestContext, watchdog := withNoProgressWatchdog(ctx, effectiveNoProgressTimeout(request.NoProgressTimeout))
	defer watchdog.Stop()
	req, err := http.NewRequestWithContext(requestContext, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	applyTransferHeaders(req, request.Headers)
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", rangeStart, part.end))
	if identity.validator.ETag != "" {
		req.Header.Set("If-Range", identity.validator.ETag)
	} else {
		req.Header.Set("If-Range", identity.validator.LastModified)
	}
	resp, err := c.doer.Do(req)
	if err != nil {
		return classifyDoError(requestContext, rawURL, err)
	}
	watchdog.Touch()
	resp.Body = &activityReadCloser{ReadCloser: resp.Body, touch: watchdog.Touch}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent {
		kind := ErrorStatusCode
		if resp.StatusCode == http.StatusOK {
			kind = ErrorRangeUnsupported
		}
		return &Error{Kind: kind, URL: rawURL, StatusCode: resp.StatusCode}
	}
	contentRange, err := parseContentRange(resp.Header.Get("Content-Range"))
	if err != nil || contentRange.unsatisfied || !contentRange.totalKnown ||
		contentRange.start != rangeStart || contentRange.end != part.end || contentRange.total != identity.total {
		if err == nil {
			err = fmt.Errorf("multipart part %d returned range %d-%d/%d", part.index, contentRange.start, contentRange.end, contentRange.total)
		}
		return &Error{Kind: ErrorIntegrity, URL: rawURL, StatusCode: resp.StatusCode, Err: err}
	}
	if !validatorMatchesState(resumeState{ETag: identity.validator.ETag, LastModified: identity.validator.LastModified}, responseValidator(resp)) {
		return &Error{Kind: ErrorIdentityMismatch, URL: rawURL, StatusCode: resp.StatusCode, Err: fmt.Errorf("multipart part %d validator changed", part.index)}
	}
	if resp.ContentLength >= 0 && resp.ContentLength != expectedRemaining {
		return &Error{Kind: ErrorIntegrity, URL: rawURL, StatusCode: resp.StatusCode, Err: fmt.Errorf("multipart part %d Content-Length=%d expected=%d", part.index, resp.ContentLength, expectedRemaining)}
	}

	var file *os.File
	if part.existing > 0 {
		info, statErr := os.Stat(part.partialPath)
		if statErr != nil {
			return &Error{Kind: ErrorDestination, URL: rawURL, Err: statErr}
		}
		if info.Size() != part.existing {
			return &Error{Kind: ErrorIntegrity, URL: rawURL, Err: fmt.Errorf("multipart part %d partial size changed from %d to %d", part.index, part.existing, info.Size())}
		}
		file, err = os.OpenFile(part.partialPath, os.O_WRONLY|os.O_APPEND, 0o600)
	} else {
		file, err = os.OpenFile(part.partialPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	}
	if err != nil {
		return &Error{Kind: ErrorDestination, URL: rawURL, Err: err}
	}

	copied, copyErr := copyWithProgress(requestContext, file, resp.Body, part.existing, expectedRemaining, true, identity.total, request.MaxBytes, func(update Progress) {
		progress(update.Downloaded)
	})
	syncErr := file.Sync()
	closeErr := file.Close()
	if copyErr != nil {
		if isIntegrityError(copyErr) {
			_ = os.Remove(part.partialPath)
		}
		if (syncErr != nil || closeErr != nil) && !errors.Is(copyErr, context.Canceled) {
			var fetchErr *Error
			if !errors.As(copyErr, &fetchErr) || fetchErr.Kind != ErrorCanceled {
				_ = os.Remove(part.partialPath)
				return &Error{Kind: ErrorDestination, URL: rawURL, Err: errors.Join(syncErr, closeErr, copyErr)}
			}
		}
		return errors.Join(addErrorURL(copyErr, rawURL), syncErr, closeErr)
	}
	if syncErr != nil {
		return &Error{Kind: ErrorDestination, URL: rawURL, Err: errors.Join(syncErr, closeErr)}
	}
	if closeErr != nil {
		return &Error{Kind: ErrorDestination, URL: rawURL, Err: closeErr}
	}
	if copied != expectedRemaining {
		_ = os.Remove(part.partialPath)
		return &Error{Kind: ErrorIntegrity, URL: rawURL, Err: fmt.Errorf("multipart part %d copied=%d expected=%d", part.index, copied, expectedRemaining)}
	}
	if err := atomicReplace(part.partialPath, part.path); err != nil {
		return &Error{Kind: ErrorDestination, URL: rawURL, Err: err}
	}
	return nil
}

func assembleMultipart(ctx context.Context, temporaryPath string, parts []multipartPart, total int64) error {
	assemblyPath := temporaryPath + ".assemble.tmp"
	output, err := os.OpenFile(assemblyPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	closeOutput := true
	removeTemp := true
	defer func() {
		if closeOutput {
			_ = output.Close()
		}
		if removeTemp {
			_ = os.Remove(assemblyPath)
		}
	}()
	written := int64(0)
	buf := make([]byte, 256*1024)
	for _, part := range parts {
		if err := ctx.Err(); err != nil {
			return err
		}
		input, err := os.Open(part.path)
		if err != nil {
			return err
		}
		copied, copyErr := copyChunkWithContext(ctx, output, input, buf)
		closeErr := input.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		if copied != part.end-part.start+1 {
			return fmt.Errorf("multipart part %d assembly length=%d", part.index, copied)
		}
		written += copied
	}
	if written != total {
		return fmt.Errorf("multipart assembly length=%d expected=%d", written, total)
	}
	if err := output.Sync(); err != nil {
		return err
	}
	if err := output.Close(); err != nil {
		return err
	}
	closeOutput = false
	if err := atomicReplace(assemblyPath, temporaryPath); err != nil {
		return err
	}
	removeTemp = false
	_ = syncParentDir(filepath.Dir(temporaryPath))
	return nil
}

func copyChunkWithContext(ctx context.Context, dst io.Writer, src io.Reader, buf []byte) (int64, error) {
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		n, readErr := src.Read(buf)
		if n > 0 {
			written, writeErr := dst.Write(buf[:n])
			total += int64(written)
			if writeErr != nil {
				return total, writeErr
			}
			if written != n {
				return total, io.ErrShortWrite
			}
		}
		if readErr == io.EOF {
			return total, nil
		}
		if readErr != nil {
			return total, readErr
		}
	}
}

// Package utils 提供通用工具函数
package utils

import (
	"archive/zip"
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// ZipFile 表示要添加到 ZIP 压缩包中的单个文件
type ZipFile struct {
	Path string // 源文件的本地路径
	Name string // 在 ZIP 压缩包中的文件名
}

// WriteZipOptions 定义原子写入 ZIP 文件时的可选配置
type WriteZipOptions struct {
	// BufferSize 指定写入缓冲区大小，大于 0 时启用缓冲写入
	BufferSize int
	// Overwrite 若为 true，允许原子替换已存在的目标文件
	Overwrite bool
	// Store 若为 true，使用无压缩 zip.Store 打包（适合 JPEG/WEBP/PNG/MP4 等已压缩媒体）
	Store bool
}

// WriteZipAtomic 以原子方式创建 ZIP 压缩包。
func WriteZipAtomic(destPath string, files []ZipFile, opts WriteZipOptions) error {
	return WriteZipAtomicContext(context.Background(), destPath, files, opts)
}

// WriteZipAtomicContext 以原子方式创建 ZIP 压缩包并响应上下文取消。
func WriteZipAtomicContext(ctx context.Context, destPath string, files []ZipFile, opts WriteZipOptions) (err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if destPath == "" {
		return fmt.Errorf("empty dest path")
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	destDir := filepath.Dir(destPath)
	if err := os.MkdirAll(destDir, 0755); err != nil {
		return err
	}

	outFile, err := os.CreateTemp(destDir, "."+filepath.Base(destPath)+".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := outFile.Name()

	closed := false
	defer func() {
		if !closed {
			_ = outFile.Close()
		}
		if err != nil {
			_ = os.Remove(tmpPath)
		}
	}()

	var writer io.Writer = outFile
	var bw *bufio.Writer
	if opts.BufferSize > 0 {
		bw = bufio.NewWriterSize(outFile, opts.BufferSize)
		writer = bw
	}

	copyBuf := make([]byte, 256*1024)
	zw := zip.NewWriter(writer)
	for _, f := range files {
		if ctxErr := ctx.Err(); ctxErr != nil {
			_ = zw.Close()
			err = ctxErr
			return err
		}
		if f.Path == "" {
			_ = zw.Close()
			err = fmt.Errorf("empty zip source path")
			return err
		}
		if f.Name == "" {
			_ = zw.Close()
			err = fmt.Errorf("empty zip entry name")
			return err
		}

		in, openErr := os.Open(f.Path)
		if openErr != nil {
			_ = zw.Close()
			err = openErr
			return err
		}

		var (
			entry     io.Writer
			createErr error
		)
		if opts.Store {
			entry, createErr = zw.CreateHeader(&zip.FileHeader{
				Name:   f.Name,
				Method: zip.Store,
			})
		} else {
			entry, createErr = zw.Create(f.Name)
		}
		if createErr != nil {
			_ = in.Close()
			_ = zw.Close()
			err = createErr
			return err
		}
		if copyErr := copyWithContext(ctx, entry, in, copyBuf); copyErr != nil {
			_ = in.Close()
			_ = zw.Close()
			err = copyErr
			return err
		}
		_ = in.Close()
	}

	if closeErr := zw.Close(); closeErr != nil {
		err = closeErr
		return err
	}
	if bw != nil {
		if flushErr := bw.Flush(); flushErr != nil {
			err = flushErr
			return err
		}
	}
	if syncErr := outFile.Sync(); syncErr != nil {
		err = syncErr
		return err
	}
	if closeErr := outFile.Close(); closeErr != nil {
		err = closeErr
		return err
	}
	closed = true

	if ctxErr := ctx.Err(); ctxErr != nil {
		err = ctxErr
		return err
	}

	if opts.Overwrite {
		if replaceErr := atomicReplaceFile(tmpPath, destPath); replaceErr != nil {
			err = replaceErr
			return err
		}
		return nil
	}
	if renameErr := os.Rename(tmpPath, destPath); renameErr != nil {
		err = renameErr
		return err
	}
	return nil
}

func copyWithContext(ctx context.Context, dst io.Writer, src io.Reader, buf []byte) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, readErr := src.Read(buf)
		if n > 0 {
			written, writeErr := dst.Write(buf[:n])
			if writeErr != nil {
				return writeErr
			}
			if written != n {
				return io.ErrShortWrite
			}
		}
		if readErr == io.EOF {
			return nil
		}
		if readErr != nil {
			return readErr
		}
	}
}

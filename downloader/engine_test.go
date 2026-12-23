package main

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func encryptAES128PKCS7(plain, key []byte, seq uint64) []byte {
	padLen := aes.BlockSize - (len(plain) % aes.BlockSize)
	padded := make([]byte, len(plain)+padLen)
	copy(padded, plain)
	for i := len(plain); i < len(padded); i++ {
		padded[i] = byte(padLen)
	}
	block, _ := aes.NewCipher(key)
	iv := make([]byte, 16)
	binary.BigEndian.PutUint64(iv[8:], seq)
	out := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(out, padded)
	return out
}

func TestM3u8ParsingAndAdFilter(t *testing.T) {
	master := `#EXTM3U
#EXT-X-STREAM-INF:BANDWIDTH=900000,RESOLUTION=640x360
640x360/video.m3u8
#EXT-X-STREAM-INF:BANDWIDTH=6000000,RESOLUTION=1920x1080
1920x1080/video.m3u8
#EXT-X-STREAM-INF:BANDWIDTH=3200000,RESOLUTION=1280x720
1280x720/video.m3u8
#EXT-X-STREAM-INF:BANDWIDTH=2000000,RESOLUTION=1280x720
https://ads.exoclick.com/banner/ad.m3u8`

	variants := parseM3u8Master(master, "https://c.surrit.com/uuid-1/playlist.m3u8")
	if len(variants) != 3 {
		t.Fatalf("expected 3 non-ad variants, got %d", len(variants))
	}
	if variants[0].Height != 1080 || variants[1].Height != 720 || variants[2].Height != 360 {
		t.Fatalf("unexpected variant order: %+v", variants)
	}

	mediaText := `#EXTM3U
#EXT-X-MEDIA-SEQUENCE:10
#EXTINF:5.0,
https://c.surrit.com/v/seg0.ts
#EXTINF:5.0,
https://c.surrit.com/v/seg1.ts
#EXT-X-DISCONTINUITY
#EXTINF:12.0,
https://promo.othercdn.net/intro.ts
#EXT-X-DISCONTINUITY
#EXTINF:5.0,
https://c.surrit.com/v/seg2.ts`
	media := parseM3u8Media(mediaText, "https://c.surrit.com/v/video.m3u8")
	if len(media.Segments) != 3 || media.SkippedAds != 1 {
		t.Fatalf("expected 3 segments & 1 skipped ad, got %d / %d", len(media.Segments), media.SkippedAds)
	}
}

func TestAES128Decrypt(t *testing.T) {
	key := []byte("0123456789abcdef")
	plain := []byte("hello missav hls segment payload!")
	enc := encryptAES128PKCS7(plain, key, 42)
	dec, err := decryptAES128(enc, key, "", 42)
	if err != nil {
		t.Fatalf("decrypt failed: %v", err)
	}
	if !bytes.Equal(dec, plain) {
		t.Fatalf("decrypted payload mismatch: got %q", string(dec))
	}
}

func TestEndToEndHLSMuxAndHardBurn(t *testing.T) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}

	tmpWork := t.TempDir()
	sampleTS := filepath.Join(tmpWork, "sample.ts")
	genCmd := exec.Command(ffmpegPath,
		"-y", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc=duration=1:size=160x90:rate=10",
		"-f", "lavfi", "-i", "anullsrc=r=44100:cl=stereo",
		"-t", "1", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac",
		"-f", "mpegts", sampleTS,
	)
	if out, err := genCmd.CombinedOutput(); err != nil {
		t.Fatalf("failed generating sample ts: %v (%s)", err, string(out))
	}
	rawTS, err := os.ReadFile(sampleTS)
	if err != nil || len(rawTS) == 0 {
		t.Fatalf("sample ts empty: %v", err)
	}

	aesKey := []byte("fedcba9876543210")
	encSeg0 := encryptAES128PKCS7(rawTS, aesKey, 0)
	encSeg1 := encryptAES128PKCS7(rawTS, aesKey, 1)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/playlist.m3u8":
			w.Write([]byte("#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=2000000,RESOLUTION=1280x720\n720p/video.m3u8\n"))
		case "/720p/video.m3u8":
			w.Write([]byte(`#EXTM3U
#EXT-X-VERSION:3
#EXT-X-MEDIA-SEQUENCE:0
#EXT-X-KEY:METHOD=AES-128,URI="/key.bin"
#EXTINF:1.0,
seg0.ts
#EXTINF:1.0,
seg1.ts
#EXTINF:5.0,
https://ads.exoclick.com/preroll/ad.ts
#EXT-X-ENDLIST
`))
		case "/key.bin":
			w.Write(aesKey)
		case "/720p/seg0.ts":
			w.Write(encSeg0)
		case "/720p/seg1.ts":
			w.Write(encSeg1)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	srt := "1\n00:00:00,100 --> 00:00:01,500\n测试中文字幕内封与硬烧\n"

	for _, mode := range []string{"mkv", "mp4_soft", "mp4_burn"} {
		t.Run("mode_"+mode, func(t *testing.T) {
			appDir := filepath.Join(tmpWork, "app_"+mode)
			dlDir := filepath.Join(tmpWork, "dl_"+mode)
			_ = os.MkdirAll(appDir, 0o755)
			dm := NewDownloadManager(appDir)
			dm.UpdateConfig(AppConfig{
				DownloadDir:    dlDir,
				Concurrency:    8,
				ProxyMode:      "direct",
				DefaultSubMode: mode,
				MaxActiveTasks: 2,
			})
			task, err := dm.CreateTask(CreateTaskRequest{
				URL:        srv.URL + "/playlist.m3u8",
				Kind:       "hls",
				Code:       "TEST-001",
				Label:      "720p",
				SRTContent: srt,
				SubMode:    mode,
			})
			if err != nil {
				t.Fatalf("CreateTask error: %v", err)
			}

			deadline := time.Now().Add(45 * time.Second)
			var finalTask DownloadTask
			for time.Now().Before(deadline) {
				cur, ok := dm.GetTask(task.ID)
				if !ok {
					t.Fatalf("task disappeared")
				}
				if cur.Status == "completed" || cur.Status == "failed" {
					finalTask = cur
					break
				}
				time.Sleep(150 * time.Millisecond)
			}
			if finalTask.Status != "completed" {
				t.Fatalf("task not completed: status=%s err=%s text=%s", finalTask.Status, finalTask.Error, finalTask.StatusText)
			}
			if finalTask.SkippedAds != 1 {
				t.Fatalf("expected 1 skipped ad, got %d", finalTask.SkippedAds)
			}
			info, err := os.Stat(finalTask.OutputPath)
			if err != nil || info.Size() == 0 {
				t.Fatalf("output missing or empty: %s (%v)", finalTask.OutputPath, err)
			}
			switch mode {
			case "mkv":
				if !strings.HasSuffix(finalTask.OutputPath, ".mkv") {
					t.Fatalf("expected .mkv output, got %s", finalTask.OutputPath)
				}
			case "mp4_soft":
				if !strings.HasSuffix(finalTask.OutputPath, ".mp4") {
					t.Fatalf("expected .mp4 output, got %s", finalTask.OutputPath)
				}
			case "mp4_burn":
				if !strings.HasSuffix(finalTask.OutputPath, "_硬字幕.mp4") {
					t.Fatalf("expected _硬字幕.mp4 output, got %s", finalTask.OutputPath)
				}
			}

			// Verify subtitle stream inside mkv/mp4_soft with ffprobe if available
			if (mode == "mkv" || mode == "mp4_soft") {
				if ffprobePath, pErr := exec.LookPath("ffprobe"); pErr == nil {
					out, _ := exec.Command(ffprobePath, "-v", "error", "-select_streams", "s", "-show_entries", "stream=codec_name:stream_tags=language", "-of", "compact", finalTask.OutputPath).CombinedOutput()
					if !strings.Contains(string(out), "language=chi") {
						t.Fatalf("expected chi subtitle stream in %s, ffprobe output: %q", finalTask.OutputPath, string(out))
					}
				}
			}
			fmt.Printf("PASS %s -> %s (%d bytes)\n", mode, filepath.Base(finalTask.OutputPath), info.Size())
		})
	}
}

package webui

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/peterwwillis/zop/internal/whisper"
)

func (s *Server) handleTranscribe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	// Hard-cap the request body: ParseMultipartForm's limit only controls
	// memory; without a body cap, uploads spill to unlimited disk temp files.
	r.Body = http.MaxBytesReader(w, r.Body, maxTranscribeUpload)

	// Parse multipart form (max 10MB in memory)
	if err := r.ParseMultipartForm(10 << 20); err != nil {
		writeError(w, http.StatusBadRequest, "invalid multipart form")
		return
	}

	file, _, err := r.FormFile("audio")
	if err != nil {
		writeError(w, http.StatusBadRequest, "missing audio file")
		return
	}
	defer file.Close()

	// Save uploaded audio to temp file
	tmpDir, err := os.MkdirTemp("", "zop-transcribe-*")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "creating temp dir")
		return
	}
	defer os.RemoveAll(tmpDir)

	inputPath := filepath.Join(tmpDir, "input.webm")
	outFile, err := os.Create(inputPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "creating temp file")
		return
	}
	if _, err := io.Copy(outFile, file); err != nil {
		outFile.Close()
		writeError(w, http.StatusInternalServerError, "saving audio")
		return
	}
	outFile.Close()

	// Check for ffmpeg
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		writeError(w, http.StatusServiceUnavailable, "ffmpeg is required for speech-to-text but was not found on the system PATH")
		return
	}

	// Convert to 16kHz mono WAV
	wavPath := filepath.Join(tmpDir, "output.wav")
	cmd := exec.Command("ffmpeg", "-i", inputPath, "-ar", "16000", "-ac", "1", "-c:a", "pcm_s16le", "-y", wavPath)
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		writeError(w, http.StatusInternalServerError, "converting audio with ffmpeg: "+err.Error())
		return
	}

	// Read WAV file
	samples, err := readWAVFloat32(wavPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "reading wav: "+err.Error())
		return
	}

	// Transcribe (seam for tests; the real call loads the whisper model)
	text, err := transcribePCM(samples)
	if err != nil {
		if errors.Is(err, whisper.ErrNotBuiltIn) {
			writeError(w, http.StatusServiceUnavailable, "whisper support is not compiled in; rebuild with -tags whisper")
			return
		}
		if errors.Is(err, whisper.ErrTranscriptionInProgress) {
			writeError(w, http.StatusTooManyRequests, "transcription already in progress; try again shortly")
			return
		}
		writeError(w, http.StatusInternalServerError, "transcription: "+err.Error())
		return
	}

	writeJSON(w, map[string]string{"text": text})
}

// readWAVFloat32 reads a 16-bit PCM WAV file and returns float32 samples in [-1, 1).
func readWAVFloat32(path string) ([]float32, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(data) < 44 {
		return nil, fmt.Errorf("wav file too short")
	}

	// Verify RIFF/WAVE header
	if string(data[0:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		return nil, fmt.Errorf("invalid wav header")
	}

	// Find fmt chunk
	var fmtOffset int
	for fmtOffset = 12; fmtOffset < len(data)-8; {
		chunkID := string(data[fmtOffset : fmtOffset+4])
		chunkSize := int(binary.LittleEndian.Uint32(data[fmtOffset+4 : fmtOffset+8]))
		if chunkID == "fmt " {
			break
		}
		fmtOffset += 8 + chunkSize
		if chunkSize%2 == 1 {
			fmtOffset++ // pad byte
		}
	}
	if fmtOffset >= len(data)-8 {
		return nil, fmt.Errorf("fmt chunk not found")
	}

	audioFormat := binary.LittleEndian.Uint16(data[fmtOffset+8 : fmtOffset+10])
	numChannels := binary.LittleEndian.Uint16(data[fmtOffset+10 : fmtOffset+12])
	sampleRate := binary.LittleEndian.Uint32(data[fmtOffset+12 : fmtOffset+16])
	bitsPerSample := binary.LittleEndian.Uint16(data[fmtOffset+22 : fmtOffset+24])

	if audioFormat != 1 {
		return nil, fmt.Errorf("unsupported wav format %d (only PCM supported)", audioFormat)
	}
	if numChannels != 1 {
		return nil, fmt.Errorf("unsupported channel count %d (only mono supported)", numChannels)
	}
	if sampleRate != 16000 {
		return nil, fmt.Errorf("unsupported sample rate %d (only 16000 Hz supported)", sampleRate)
	}
	if bitsPerSample != 16 {
		return nil, fmt.Errorf("unsupported bits per sample %d (only 16-bit supported)", bitsPerSample)
	}

	// Find data chunk
	var dataOffset int
	for dataOffset = 12; dataOffset < len(data)-8; {
		chunkID := string(data[dataOffset : dataOffset+4])
		chunkSize := int(binary.LittleEndian.Uint32(data[dataOffset+4 : dataOffset+8]))
		if chunkID == "data" {
			break
		}
		dataOffset += 8 + chunkSize
		if chunkSize%2 == 1 {
			dataOffset++
		}
	}
	if dataOffset >= len(data)-8 {
		return nil, fmt.Errorf("data chunk not found")
	}
	dataSize := int(binary.LittleEndian.Uint32(data[dataOffset+4 : dataOffset+8]))
	pcmStart := dataOffset + 8
	if pcmStart+dataSize > len(data) {
		dataSize = len(data) - pcmStart
	}

	pcm := data[pcmStart : pcmStart+dataSize]
	numSamples := len(pcm) / 2
	samples := make([]float32, numSamples)
	const denom = 32768.0
	for i := 0; i < numSamples; i++ {
		sample := int16(binary.LittleEndian.Uint16(pcm[i*2 : i*2+2]))
		samples[i] = float32(sample) / denom
	}
	return samples, nil
}

// transcribePCM is the seam over whisper.TranscribePCM so handler tests can
// simulate contention and build states without a model.
var transcribePCM = whisper.TranscribePCM

// maxTranscribeUpload caps the total transcribe request body (audio plus
// multipart overhead).
const maxTranscribeUpload = 20 << 20 // 20 MiB

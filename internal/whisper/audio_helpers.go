package whisper

import "math"

// rmsAmplitudeFloat32 returns RMS amplitude for normalized float32 audio after
// removing the frame mean (DC offset). Some devices expose a strong DC bias;
// subtracting the mean makes VAD robust across different microphones.
func rmsAmplitudeFloat32(samples []float32) float64 {
	if len(samples) == 0 {
		return 0
	}

	var mean float64
	for _, s := range samples {
		mean += float64(s)
	}
	mean /= float64(len(samples))

	var sumSq float64
	for _, s := range samples {
		v := float64(s) - mean
		sumSq += v * v
	}

	return math.Sqrt(sumSq / float64(len(samples)))
}

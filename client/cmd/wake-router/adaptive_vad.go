package main

import "yagpt-client/internal/speechvad"

// Use the same quiet-speech detector in explicitly activated sessions
// and in the station client's independent local wake pipeline.
type adaptiveVAD = speechvad.Detector

//go:build !linux && !darwin && !windows

package pluginsdk

import "os"

const canWatchPipes = false

func pipeHasNoReader(*os.File) bool { return false }

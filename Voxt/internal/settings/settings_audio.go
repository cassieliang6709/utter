package settings

// MuteOn reports whether recordings mute the system's output: the user's
// choice, else on.
func (a Audio) MuteOn() bool { return a.MuteOutput == nil || *a.MuteOutput }

// PreferBuiltInOverBluetoothOn reports whether recordings avoid a Bluetooth
// system default input in favor of the Mac's built-in microphone: on by default.
func (a Audio) PreferBuiltInOverBluetoothOn() bool {
	return a.PreferBuiltInOverBluetooth == nil || *a.PreferBuiltInOverBluetooth
}

// WarmKeepAliveOn reports whether built-in and USB microphones stay warm for
// instant follow-up dictation: on by default.
func (a Audio) WarmKeepAliveOn() bool {
	return a.WarmKeepAlive == nil || *a.WarmKeepAlive
}

// WarmKeepAliveSeconds returns the warm keep-alive duration in seconds, or 0
// when disabled.
func (a Audio) WarmKeepAliveSeconds() float64 {
	if !a.WarmKeepAliveOn() {
		return 0
	}
	return DefaultWarmKeepAliveSeconds
}

// DefaultSoundVolume is the cues' volume until the user sets one.
const DefaultSoundVolume = 70

// SoundVolumeOrDefault is the cues' volume in percent: SoundVolume, or
// DefaultSoundVolume when unset (0); a negative one is muted.
func (a Audio) SoundVolumeOrDefault() int {
	switch {
	case a.SoundVolume == 0:
		return DefaultSoundVolume
	case a.SoundVolume < 0:
		return 0
	}
	return min(a.SoundVolume, 100)
}

// SetSoundVolume keeps v (percent) as the cues' volume; 0 is stored as
// muted (-1), as 0 is unset.
func (a *Audio) SetSoundVolume(v int) {
	if v <= 0 {
		a.SoundVolume = -1
		return
	}
	a.SoundVolume = min(v, 100)
}

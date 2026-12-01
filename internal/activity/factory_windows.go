//go:build windows

package activity

func newActor(mode Mode, key Key, opts Options) (Actor, error) {
	switch mode {
	case ModeMouse:
		return &winInput{mouse: true, key: key, name: "windows/mouse"}, nil
	case ModeKey:
		return &winInput{keyboard: true, key: key, name: "windows/key"}, nil
	case ModeInhibit:
		return newWinInhibit()
	}
	inh, err := newWinInhibit()
	if err != nil {
		return nil, err
	}
	in := &winInput{mouse: true, keyboard: true, key: key, name: "input"}
	return &multi{name: "windows/both", parts: []Actor{in, inh}}, nil
}

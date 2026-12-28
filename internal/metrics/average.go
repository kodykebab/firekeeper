package metrics

// Average joins the frames of a period into one frame.
type Average struct {
	targets map[string]map[string]*total
}

type total struct {
	sum     float64
	highest float64
	count   int
	gap     Gap
}

// Add adds one frame.
func (a *Average) Add(frame Frame) {
	if a.targets == nil {
		a.targets = map[string]map[string]*total{}
	}
	for target, set := range frame {
		totals := a.targets[target]
		if totals == nil {
			totals = map[string]*total{}
			a.targets[target] = totals
		}
		for name, reading := range set {
			current := totals[name]
			if current == nil {
				current = &total{}
				totals[name] = current
			}
			if reading.Gap != GapNone {
				current.gap = reading.Gap
				continue
			}
			if current.count == 0 || reading.Value > current.highest {
				current.highest = reading.Value
			}
			current.sum += reading.Value
			current.count++
		}
	}
}

// Frame returns the averages. A metric without any value keeps its last reason.
func (a *Average) Frame() Frame {
	frame := Frame{}
	for target, totals := range a.targets {
		set := Set{}
		for name, current := range totals {
			switch {
			case current.count == 0:
				set[name] = Missing(current.gap)
			case highest[name]:
				set[name] = Value(current.highest)
			case summed[name]:
				set[name] = Value(current.sum)
			default:
				set[name] = Value(current.sum / float64(current.count))
			}
		}
		frame[target] = set
	}
	return frame
}

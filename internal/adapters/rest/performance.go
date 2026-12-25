package rest

import "cobranch.dev/internal/services/code"

// performance is p as the API shows it: the averages only when a run or a delivery succeeded.
func performance(p code.Performance) Performance {
	out := Performance{Days: int32(p.Days), SuccessCount: int32(p.SuccessCount), FailureCount: int32(p.FailureCount)}
	if p.SuccessCount > 0 {
		waitSeconds, runSeconds := p.Wait.Seconds(), p.Run.Seconds()
		out.WaitSeconds, out.RunSeconds = &waitSeconds, &runSeconds
	}
	return out
}

// estimate is p as the API shows it, nil for none.
func estimate(p *code.Performance) *Performance {
	if p == nil {
		return nil
	}
	out := performance(*p)
	return &out
}

// performances are spans as the API shows them, nil for none.
func performances(spans []code.Performance) *[]Performance {
	if len(spans) == 0 {
		return nil
	}
	out := mapAll(spans, performance)
	return &out
}

package splitllm

import (
	"context"
	"errors"
	"sync"
	"testing"
)

type fakeCallLocker struct {
	mu    sync.Mutex
	calls []Job
	err   error
	begin func(*Job)
}

func (f *fakeCallLocker) BeginCall(_ context.Context, job *Job) error {
	f.mu.Lock()
	f.calls = append(f.calls, *job)
	err := f.err
	fn := f.begin
	f.mu.Unlock()
	if fn != nil {
		fn(job)
	}
	return err
}

func (f *fakeCallLocker) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

type fakeAcker struct {
	mu        sync.Mutex
	jobs      []Job
	errs      []error
	resultErr error
}

func (f *fakeAcker) Ack(_ context.Context, job Job, processErr error) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.jobs = append(f.jobs, job)
	f.errs = append(f.errs, processErr)
	return f.resultErr
}

func TestWorkerBeginCallRunsBeforeInvokerAndAdvancesAttemptRev(t *testing.T) {
	h := newWorkerHarness(t)
	locker := &fakeCallLocker{begin: func(job *Job) {
		if job.AttemptRev != 1 {
			t.Errorf("BeginCall AttemptRev = %d, want 1", job.AttemptRev)
		}
		job.AttemptRev = 2
	}}
	acker := &fakeAcker{}
	h.worker.locker = locker
	h.worker.acker = acker
	var order []string
	h.invoker.invoke = func(_ context.Context, inv Invocation) (Result, error) {
		order = append(order, "invoke")
		if inv.Job.AttemptRev != 2 {
			t.Errorf("invocation AttemptRev = %d, want 2", inv.Job.AttemptRev)
		}
		return Result{ProviderStatus: 200, Output: []byte(`{"items":[]}`), UsageKnown: true, CostMicros: 1}, nil
	}
	job := h.job()
	job.AttemptRev = 1
	locker.begin = func(j *Job) {
		order = append(order, "locker")
		if j.AttemptRev != 1 {
			t.Errorf("BeginCall AttemptRev = %d, want 1", j.AttemptRev)
		}
		j.AttemptRev = 2
	}
	if err := h.worker.Process(context.Background(), job); err != nil {
		t.Fatalf("Process: %v", err)
	}
	if len(order) != 2 || order[0] != "locker" || order[1] != "invoke" {
		t.Fatalf("call order = %v, want locker before invoke", order)
	}
	if locker.count() != 1 || h.invoker.count() != 1 || h.writer.count() != 1 {
		t.Fatalf("counts locker=%d invoker=%d writer=%d, want 1/1/1", locker.count(), h.invoker.count(), h.writer.count())
	}
	if got := h.writer.writes[0].AttemptRev; got != 2 {
		t.Fatalf("writer AttemptRev = %d, want 2", got)
	}
	if len(acker.jobs) != 1 || acker.jobs[0].ID != job.ID || acker.errs[0] != nil {
		t.Fatalf("acker = jobs:%+v errs:%v, want one nil outcome for %s", acker.jobs, acker.errs, job.ID)
	}
}

func TestWorkerLockerErrorPreventsProviderCall(t *testing.T) {
	h := newWorkerHarness(t)
	lockerErr := ErrCallAlreadyClaimed
	locker := &fakeCallLocker{err: lockerErr}
	acker := &fakeAcker{}
	h.worker.locker = locker
	h.worker.acker = acker
	job := h.job()
	err := h.worker.Process(context.Background(), job)
	if !errors.Is(err, ErrCallAlreadyClaimed) {
		t.Fatalf("Process = %v, want ErrCallAlreadyClaimed", err)
	}
	if h.invoker.count() != 0 || h.writer.count() != 0 {
		t.Fatalf("locked duplicate called provider/writer: invoker=%d writer=%d", h.invoker.count(), h.writer.count())
	}
	if len(acker.errs) != 1 || !errors.Is(acker.errs[0], ErrCallAlreadyClaimed) {
		t.Fatalf("acker errs = %v, want ErrCallAlreadyClaimed", acker.errs)
	}
}

func TestWorkerAckReceivesProcessErrorsAndItsOwnErrorIsIgnored(t *testing.T) {
	t.Run("invoker error delivered to acker", func(t *testing.T) {
		h := newWorkerHarness(t)
		acker := &fakeAcker{}
		h.worker.locker = &fakeCallLocker{begin: func(j *Job) { j.AttemptRev = 2 }}
		h.worker.acker = acker
		h.invoker.invoke = func(context.Context, Invocation) (Result, error) {
			return Result{}, errors.New("provider transport failed")
		}
		err := h.worker.Process(context.Background(), h.job())
		if err == nil {
			t.Fatal("Process succeeded despite invoker error")
		}
		if len(acker.errs) != 1 || acker.errs[0] == nil || h.writer.count() != 0 {
			t.Fatalf("acker errs=%v writer=%d, want one error and zero writes", acker.errs, h.writer.count())
		}
	})

	t.Run("writer error delivered to acker", func(t *testing.T) {
		h := newWorkerHarness(t)
		acker := &fakeAcker{}
		h.worker.locker = &fakeCallLocker{begin: func(j *Job) { j.AttemptRev = 2 }}
		h.worker.acker = acker
		h.writer.err = errors.New("write-back transaction failed")
		err := h.worker.Process(context.Background(), h.job())
		if err == nil {
			t.Fatal("Process succeeded despite writer error")
		}
		if h.invoker.count() != 1 || len(acker.errs) != 1 || acker.errs[0] == nil {
			t.Fatalf("invoker=%d acker errs=%v", h.invoker.count(), acker.errs)
		}
	})

	t.Run("ack error does not change successful process result", func(t *testing.T) {
		h := newWorkerHarness(t)
		acker := &fakeAcker{resultErr: errors.New("lease stale")}
		h.worker.locker = &fakeCallLocker{begin: func(j *Job) { j.AttemptRev = 2 }}
		h.worker.acker = acker
		if err := h.worker.Process(context.Background(), h.job()); err != nil {
			t.Fatalf("Process = %v, want nil", err)
		}
		if len(acker.errs) != 1 || acker.errs[0] != nil {
			t.Fatalf("acker outcomes = %v, want [nil]", acker.errs)
		}
	})
}

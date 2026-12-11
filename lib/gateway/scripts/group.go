package scripts

import (
	"context"
	"os/exec"
	"syscall"
	"time"
)

// waitExited waits for a leader's exit without reaping it: leaderExited,
// for this platform. Tests replace it.
var waitExited = leaderExited

// signalGroup ends the process group pgid. Only waitGroup calls it, while
// the group's leader is unreaped. Tests wrap it.
var signalGroup = func(pgid int) { _ = syscall.Kill(-pgid, syscall.SIGKILL) }

// drainGrace is how long waitGroup waits for a command's stdin and output
// to finish once its leader has exited, or once it ended the group: a
// process left in the background, or one that left the group, may still
// hold them.
// exec's WaitDelay gave the same second.
const drainGrace = time.Second

// waitGroup waits for cmd, which this process started as the leader of a
// process group of its own, and ends that group if ctx ends first.
// drained, when not nil, closes once cmd's stdin has all been written and
// its output all read, through pipes the caller owns: exec then copies
// nothing, and Wait waits on the process alone. After the leader exits,
// waitGroup waits drainGrace for drained; a process left in the
// background that still holds those pipes then stays, and the
// error is exec.ErrWaitDelay, as exec's WaitDelay gives it. The deadline
// ends the group while waitGroup waits. killed says the group was ended.
//
// A group's id is its leader's pid, which stays reserved until the leader
// is reaped, and only cmd.Wait here reaps it. So waitGroup waits for the
// leader to exit without reaping it (waitExited), decides whether to end
// the group, and only then calls cmd.Wait: it never signals an id that
// another process may have been given. Where waitExited can't wait
// (another platform, or it fails), waitGroup fails closed: it never
// signals, and only waits (guardedWait), so a command past its deadline
// runs on until it ends by itself.
func waitGroup(ctx context.Context, cmd *exec.Cmd, drained <-chan struct{}) (killed bool, err error) {
	pid := cmd.Process.Pid
	exited := make(chan error, 1)
	go func() { exited <- waitExited(pid) }()
	var werr error
	select {
	case werr = <-exited:
	case <-ctx.Done():
		select {
		case werr = <-exited: // waitExited answered first: act on that
		default:
			signalGroup(pid) // waitExited still waits, so the leader is unreaped
			killed = true
			werr = <-exited
		}
	}
	if werr != nil && !killed {
		return false, guardedWait(cmd, drained)
	}
	outputLeft := false
	if drained != nil {
		grace := time.NewTimer(drainGrace)
		defer grace.Stop()
		select {
		case <-drained:
		case <-grace.C:
			outputLeft = true
		case <-ctx.Done():
			if !killed {
				signalGroup(pid) // the leader is a zombie: unreaped
				killed = true
			}
			select {
			case <-drained:
			case <-grace.C:
			}
		}
	}
	err = cmd.Wait()
	if outputLeft && err == nil {
		err = exec.ErrWaitDelay
	}
	return killed, err
}

// guardedWait is waitGroup where the leader's exit can't be waited for
// without reaping it. It fails closed: it never signals the group, since
// it can't tell that the leader is still unreaped. It waits for cmd, and
// then drainGrace for drained; a command that runs past ctx's deadline is
// missed here.
func guardedWait(cmd *exec.Cmd, drained <-chan struct{}) error {
	err := cmd.Wait()
	if drained != nil {
		select {
		case <-drained:
		case <-time.After(drainGrace):
			if err == nil {
				err = exec.ErrWaitDelay
			}
		}
	}
	return err
}

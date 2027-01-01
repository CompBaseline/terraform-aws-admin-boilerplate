package closedloop

import (
	"path/filepath"
	"time"
)

// Worker は、担当の開始、現在の窓の照会、公開用の所見の保存、または完了を記録します。
// checkpoint と finish には呼び出し元 session の担当窓 ID が必要です。finding では窓 ID を省略できます。
func (s Store) Worker(session, action, id, note string) (string, error) {
	if !sessionID.MatchString(session) {
		return "", ErrNoWindow
	}
	release, err := s.lock()
	if err != nil {
		return "", err
	}
	defer release()

	w, ok, err := s.sessionWindow(session)
	if err != nil {
		return "", err
	}
	now := s.Now().UTC()
	switch action {
	case "finding":
		if !ok || w.Closed != 0 || (id != "" && w.ID != id) {
			return "", ErrNoWindow
		}
		w.Checkpoint = note
		w.FindingApproved = false
		if err := writeMeta(filepath.Join(s.Root, "windows", w.ID), w); err != nil {
			return "", err
		}
		return w.ID, nil
	case "start":
		if !ok {
			return "", ErrNoWindow
		}
		return s.startWorker(w, session, now)
	case "status":
		if !ok || !w.Worker || w.Closed != 0 {
			return "", ErrNoWindow
		}
		return w.ID, nil
	case "checkpoint", "finish":
		if !ok || !w.Worker || w.ID != id {
			return "", ErrNoWindow
		}
		return s.updateWorker(w, action, note, now)
	default:
		return "", ErrEvent
	}
}

func (s Store) startWorker(w Window, session string, now time.Time) (string, error) {
	if w.Worker && w.Closed == 0 {
		return w.ID, nil
	}
	ev := Event{SessionID: session, Agent: w.Agent, Transcript: w.Transcript, worker: true}
	if err := s.switchWindow(ev, now); err != nil {
		return "", err
	}
	next, err := s.openWindow(session)
	return next.ID, err
}

func (s Store) updateWorker(w Window, action, note string, now time.Time) (string, error) {
	if w.Closed != 0 {
		if action == "finish" {
			return w.ID, nil
		}
		return "", ErrNoWindow
	}
	if action == "finish" {
		w.Closed = now.UnixMilli()
	} else {
		w.Checkpoint = note
		w.FindingApproved = false
	}
	if err := writeMeta(filepath.Join(s.Root, "windows", w.ID), w); err != nil {
		return "", err
	}
	return w.ID, nil
}

// Finding は、窓が開いていて所見があれば、その所見を返します。
func (s Store) Finding(id string) (string, error) {
	if !ValidWindowID(id) {
		return "", ErrNoWindow
	}
	w, err := s.readWindow(id)
	if err != nil {
		return "", err
	}
	if w.Closed != 0 || w.Checkpoint == "" {
		return "", ErrNoWindow
	}
	return w.Checkpoint, nil
}

// ApproveFinding は、表示後に所見が変わっていないときだけ、公開の承認を保存します。
func (s Store) ApproveFinding(id, reviewed string) error {
	if !ValidWindowID(id) || reviewed == "" {
		return ErrNoWindow
	}
	release, err := s.lock()
	if err != nil {
		return err
	}
	defer release()
	w, err := s.readWindow(id)
	if err != nil {
		return err
	}
	if w.Closed != 0 || w.Checkpoint != reviewed {
		return ErrNoWindow
	}
	w.FindingApproved = true
	return writeMeta(filepath.Join(s.Root, "windows", w.ID), w)
}

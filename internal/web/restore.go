package web

import (
	"errors"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"

	"github.com/wymp/squirrel/internal/restic"
	"github.com/wymp/squirrel/internal/restore"
)

// Getting files back (task 0037): /backups/restore browses a target's snapshots by set, date and path, downloads a
// file or a folder (as a zip), and restores files and folders, into a new folder beside the live ones or, if the
// owner says so, over them.

type restoreData struct {
	Status *restore.Status
	Dests  []restore.Destination
	Dest   *restore.Destination
	Sets   []restore.Set
	Set    *restore.Set
	Found  *restore.Found
	Rel    string
	Crumbs []crumb
	Nodes  []nodeRow
	Folder string // the folder a restore of this snapshot lands in
	Err    string
}

type crumb struct {
	Name, URL string
}

type nodeRow struct {
	restic.Node
	Rel, URL, Download string
}

// restoreURL is the page for a target, snapshot and path; empty parts are left out.
func restoreURL(dest, set, snap, rel string) string {
	q := url.Values{}
	if dest != "" {
		q.Set("dest", dest)
	}
	if set != "" {
		q.Set("set", set)
	}
	if snap != "" {
		q.Set("snap", snap)
	}
	if rel != "" && rel != "/" {
		q.Set("path", rel)
	}
	if len(q) == 0 {
		return "/backups/restore"
	}
	return "/backups/restore?" + q.Encode()
}

func downloadURL(dest, snap, rel string) string {
	return "/backups/restore/download?" + url.Values{"dest": {dest}, "snap": {snap}, "path": {rel}}.Encode()
}

func (s *Server) restorePage(w http.ResponseWriter, r *http.Request) {
	if s.Restore == nil || !s.Config.Get().Capabilities.SyncHub {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	d := pageData{Title: "Get files back", Nav: "backups", Doc: s.Config.Get()}
	rd := &restoreData{}
	d.Restore = rd
	switch {
	case r.URL.Query().Get("started") != "":
		d.Notice = "The restore has started."
	}
	status := http.StatusOK
	defer func() { s.render(w, r, "restore", status, d) }()
	var err error
	if rd.Status, err = s.Restore.Status(ctx); err != nil {
		s.Log.Error("restore status", "err", err)
	}
	if rd.Dests, err = s.Restore.Destinations(ctx); err != nil {
		rd.Err = "Couldn't list the backup targets: " + err.Error()
		return
	}
	q := r.URL.Query()
	destID := q.Get("dest")
	if destID == "" && len(rd.Dests) == 1 {
		destID = rd.Dests[0].ID
	}
	for i := range rd.Dests {
		if rd.Dests[i].ID == destID {
			rd.Dest = &rd.Dests[i]
		}
	}
	if rd.Dest == nil {
		if destID != "" {
			status, rd.Err = http.StatusNotFound, "There's no such backup target."
		}
		return
	}
	if snap := q.Get("snap"); snap != "" {
		s.restoreBrowse(r, rd, snap, q.Get("path"), &status)
		return
	}
	if rd.Sets, err = s.Restore.Sets(ctx, rd.Dest.ID); err != nil {
		s.Log.Warn("listing backups", "dest", rd.Dest.ID, "err", err)
		status, rd.Err = http.StatusBadGateway, "Couldn't read the backups at "+rd.Dest.Name+": "+restoreMessage(err)
		return
	}
	if setID := q.Get("set"); setID != "" {
		for i := range rd.Sets {
			if rd.Sets[i].ID == setID {
				rd.Set = &rd.Sets[i]
			}
		}
		if rd.Set == nil {
			status, rd.Err = http.StatusNotFound, "There are no backups of that set at "+rd.Dest.Name+"."
		}
	}
}

func (s *Server) restoreBrowse(r *http.Request, rd *restoreData, snap, rel string, status *int) {
	ctx := r.Context()
	f, err := s.Restore.Find(ctx, rd.Dest.ID, snap)
	if err != nil {
		*status, rd.Err = http.StatusNotFound, "That backup isn't at "+rd.Dest.Name+": "+restoreMessage(err)
		return
	}
	rd.Found, rd.Folder = f, s.Restore.FolderName(f.Snapshot.Time)
	if rel, err = restore.CleanRel(rel); err != nil {
		*status, rd.Err = http.StatusBadRequest, "That isn't a path in the backup."
		return
	}
	rd.Rel = rel
	rd.Crumbs = []crumb{{Name: f.Set.Name, URL: restoreURL(rd.Dest.ID, "", f.Snapshot.ID, "/")}}
	if rel != "/" {
		parts := strings.Split(strings.TrimPrefix(rel, "/"), "/")
		for i, p := range parts {
			rd.Crumbs = append(rd.Crumbs, crumb{Name: p, URL: restoreURL(rd.Dest.ID, "", f.Snapshot.ID, "/"+strings.Join(parts[:i+1], "/"))})
		}
	}
	nodes, err := s.Restore.List(ctx, f, rel)
	if err != nil {
		s.Log.Warn("listing a backup", "dest", rd.Dest.ID, "snapshot", f.Snapshot.ID, "path", rel, "err", err)
		*status, rd.Err = http.StatusBadGateway, "Couldn't read that folder in the backup: "+restoreMessage(err)
		return
	}
	for _, n := range nodes {
		nrel := path.Join(rel, n.Name)
		row := nodeRow{Node: n, Rel: nrel, Download: downloadURL(rd.Dest.ID, f.Snapshot.ID, nrel)}
		if n.IsDir() {
			row.URL = restoreURL(rd.Dest.ID, "", f.Snapshot.ID, nrel)
		}
		rd.Nodes = append(rd.Nodes, row)
	}
}

// restoreDownload streams a file, or a folder as a zip, out of a backup.
func (s *Server) restoreDownload(w http.ResponseWriter, r *http.Request) {
	if s.Restore == nil || !s.Config.Get().Capabilities.SyncHub {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	q := r.URL.Query()
	f, err := s.Restore.Find(ctx, q.Get("dest"), q.Get("snap"))
	if err != nil {
		http.Error(w, "That backup isn't there: "+restoreMessage(err), http.StatusNotFound)
		return
	}
	n, err := s.Restore.Stat(ctx, f, q.Get("path"))
	switch {
	case errors.Is(err, restore.ErrNotFound) || errors.Is(err, restore.ErrBadPath):
		http.Error(w, "That isn't in the backup.", http.StatusNotFound)
		return
	case err != nil:
		http.Error(w, "Couldn't read the backup: "+restoreMessage(err), http.StatusBadGateway)
		return
	case !n.IsDir() && n.Type != "file":
		http.Error(w, "Only files and folders can be downloaded.", http.StatusBadRequest)
		return
	}
	name, ctype := n.Name, "application/octet-stream"
	if n.IsDir() {
		name, ctype = n.Name+".zip", "application/zip"
	} else {
		w.Header().Set("Content-Length", strconv.FormatInt(n.Size, 10))
	}
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	w.Header().Set("Cache-Control", "no-store")
	if err := s.Restore.Download(ctx, f, n, w); err != nil {
		// The headers are gone; the download ends short, which the browser shows as failed.
		s.Log.Warn("download from a backup", "snapshot", f.Snapshot.ID, "path", n.Path, "err", err)
		panic(http.ErrAbortHandler)
	}
}

// startRestore restores the chosen files and folders.
func (s *Server) startRestore(w http.ResponseWriter, r *http.Request) {
	if s.Restore == nil || !s.Config.Get().Capabilities.SyncHub {
		http.NotFound(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	destID, snap, rel := r.PostFormValue("dest"), r.PostFormValue("snap"), r.PostFormValue("at")
	back := restoreURL(destID, "", snap, rel)
	fail := func(status int, msg string) {
		d := pageData{Title: "Get files back", Nav: "backups", Doc: s.Config.Get(), Error: msg}
		d.Restore = &restoreData{}
		d.Restore.Status, _ = s.Restore.Status(ctx)
		d.Next = back
		s.render(w, r, "restore", status, d)
	}
	f, err := s.Restore.Find(ctx, destID, snap)
	if err != nil {
		fail(http.StatusNotFound, "That backup isn't there: "+restoreMessage(err)+".")
		return
	}
	req := restore.Request{Paths: r.PostForm["path"], Overwrite: r.PostFormValue("mode") == "over"}
	if r.PostFormValue("all") != "" {
		req.Paths = []string{rel}
	}
	if len(req.Paths) == 0 {
		fail(http.StatusBadRequest, "Choose the files and folders to restore.")
		return
	}
	if req.Overwrite && r.PostFormValue("confirm") != "yes" {
		fail(http.StatusBadRequest, "Nothing was restored: confirm that the files there now may be replaced.")
		return
	}
	if err := s.Restore.Start(ctx, f, req); err != nil {
		s.Log.Warn("starting a restore", "err", err)
		fail(http.StatusConflict, "Nothing was restored: "+restoreMessage(err)+".")
		return
	}
	s.Log.Info("restore started", "dest", destID, "snapshot", f.Snapshot.ID, "paths", req.Paths, "overwrite", req.Overwrite)
	http.Redirect(w, r, "/backups/restore?started=1", http.StatusSeeOther)
}

// restoreMessage says what went wrong in the owner's terms.
func restoreMessage(err error) string {
	switch {
	case errors.Is(err, restic.ErrUnreachable):
		return "the target isn't answering"
	case errors.Is(err, restic.ErrWrongPassword):
		return "the target refused this unit's password"
	case errors.Is(err, restic.ErrNotExist):
		return "there are no backups there yet"
	case errors.Is(err, restore.ErrBusy), errors.Is(err, restore.ErrUnknownSnapshot), errors.Is(err, restore.ErrUnknownDest),
		errors.Is(err, restore.ErrBadPath), errors.Is(err, restore.ErrNotFound):
		return err.Error()
	}
	var re *restic.Error
	if errors.As(err, &re) {
		return re.Output
	}
	return helperMessage(err)
}

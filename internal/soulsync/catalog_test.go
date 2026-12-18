package soulsync

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Answers shaped like SoulSync 3.7.2's, trimmed to what soulseerr reads plus a
// few fields it must ignore.
const (
	searchAnswer = `{"alternate_sources":["itunes","deezer"],"db_artists":[],"metadata_source":"spotify","primary_source":"spotify","source_available":true,
"spotify_albums":[
 {"album_type":"album","artist":"Anders Matthesen","id":"1615058967","image_url":"https://is1-ssl.mzstatic.com/image/thumb/Music122/v4/0a/6b/600x600bb.jpg","name":"Ternet Ninja (Soundtrack)","release_date":"2018-12-25","source":"spotify","total_tracks":6,"external_urls":{"itunes":"https://music.apple.com/dk/album/1615058967","itunes_artist_id":"130053767"}},
 {"album_type":"single","artist":"Anders Matthesen","id":"0XMKs0tlroeioNAR4l0g1a","image_url":"https://i.scdn.co/image/tema","name":"Ternet Tema (Ternet Ninja)","release_date":"2022","source":"spotify","total_tracks":1,"external_urls":{"spotify":"https://open.spotify.com/album/0XMKs0tlroeioNAR4l0g1a"}},
 {"album_type":"album","artist":"x","id":"../../etc","name":"bad id","source":"spotify"},
 {"album_type":"album","artist":"x","id":"123","name":"","source":"spotify"}
],
"spotify_artists":[
 {"external_urls":{"spotify":"https://open.spotify.com/artist/7lfNtC2f8xbSmyDT5WAOFH"},"followers":null,"id":"7lfNtC2f8xbSmyDT5WAOFH","image_url":"https://i.scdn.co/image/mm","name":"Magnus Millang","source":"spotify"}
],"spotify_playlists":[],"spotify_tracks":[{"id":"6bFFeg23rxLfd5eQmR97hB","name":"Pesto (Ternet Ninja)"}]}`

	ternetAnswer = `{"album":{"_source":"spotify","album_type":"ep","artist":"Anders Matthesen","artist_id":"7ywx4levGzk6v90WXQToXe","artists":[{"id":"7ywx4levGzk6v90WXQToXe","name":"Anders Matthesen"}],
"external_urls":{"spotify":"https://open.spotify.com/album/0BIqGyO8QPN16XKQ1e9eD2"},"genres":[""],"id":"0BIqGyO8QPN16XKQ1e9eD2","image_url":"https://i.scdn.co/image/small",
"images":[{"height":300,"url":"https://i.scdn.co/image/small","width":300},{"height":640,"url":"https://i.scdn.co/image/big","width":640}],"label":"Kontra Agency","name":"Ternet Ninja (Soundtrack)","release_date":"2018-12-25","total_tracks":6},
"resolved_album_id":"0BIqGyO8QPN16XKQ1e9eD2","source":"spotify","source_priority":["spotify"],"success":true,
"tracks":[
 {"artists":["Anders Matthesen"],"disc_number":1,"duration_ms":60291,"id":"3mDgtSrLgSoBgn82UekNro","name":"Jessicas sang (Ternet Ninja)","track_number":1},
 {"artists":[{"id":"x","name":"Anders Matthesen"},{"name":"Jack Oliver"}],"disc_number":1,"duration_ms":176450,"id":"6bFFeg23rxLfd5eQmR97hB","name":"Pesto (Ternet Ninja)","track_number":"2"}
]}`

	doubleAnswer = `{"album":{"album_type":"album","artist":"The Smashing Pumpkins","artist_id":"","id":"1097861387","images":[{"height":3000,"url":"https://is1-ssl.mzstatic.com/image/thumb/3000x3000bb.jpg","width":3000}],"name":"Mellon Collie","release_date":"1995-10-23","total_tracks":0,"external_urls":{}},
"source":"itunes","success":true,"tracks":[
 {"artists":["The Smashing Pumpkins"],"disc_number":1,"id":1001,"name":"Mellon Collie and the Infinite Sadness","track_number":1},
 {"artists":["The Smashing Pumpkins"],"disc_number":2,"id":2001,"name":"Where Boys Fear to Tread","track_number":1}
]}`

	compilationAnswer = `{"album":{"album_type":"compilation","artist":"Various Artists","id":"304074527","image_url":"https://e-cdns-images.dzcdn.net/images/cover/x/500x500.jpg","name":"Julemusik 2021","release_date":"2021-10-15"},
"source":"deezer","success":true,"tracks":[
 {"artists":["Anders Matthesen"],"disc_number":1,"id":"18","name":"Jul på Vesterbro","track_number":18},
 {"artists":["Burhan G"],"id":"1","name":"Tinka"}
]}`

	// What SoulSync 3.7.2 answers for an iTunes or Deezer ID it does not know: a
	// 200 with another source's guess.
	bogusAnswer = `{"album":{"_source":"discogs","album_type":"album","artist":"Unknown Artist","artist_id":"","id":"999","name":"Unknown Album","provider":"discogs","source":"discogs"},
"source":"itunes","success":true,"tracks":[{"artists":["Unknown Artist"],"id":"1","name":"Track 1","track_number":1}]}`

	// A Deezer album as SoulSync 3.7.2 answers it: no label, no external_urls.
	deezerAnswer = `{"album":{"_source":"deezer","album_type":"album","artist":"Radiohead","artist_id":"399","artist_name":"Radiohead","artists":[{"id":"399","name":"Radiohead"}],
"duration_ms":3218000,"id":"14879699","image_url":"https://e-cdns-images.dzcdn.net/images/cover/x/500x500.jpg","images":[{"height":1000,"url":"https://e-cdns-images.dzcdn.net/images/cover/x/1000x1000.jpg","width":1000}],
"name":"OK Computer","provider":"deezer","release_date":"1997-05-21","source":"deezer","total_tracks":12},
"source":"deezer","success":true,"tracks":[
 {"_source":"deezer","album":{"id":"14879699"},"artists":["Radiohead"],"disc_number":1,"duration_ms":284000,"explicit":false,"external_ids":{"isrc":"GBAYE9700141"},"external_urls":{"deezer":"https://www.deezer.com/track/137217782"},
  "id":"137217782","isrc":"GBAYE9700141","musicbrainz_id":"","name":"Airbag","preview_url":null,"provider":"deezer","source":"deezer","track_number":1,"uri":""}
]}`

	// A search while SoulSync's primary source is Deezer.
	deezerSearchAnswer = `{"primary_source":"deezer","alternate_sources":["spotify"],
"deezer_albums":[{"album_type":"album","artist":"Radiohead","id":"14879699","image_url":"https://e-cdns-images.dzcdn.net/images/cover/x/500x500.jpg","name":"OK Computer","release_date":"1997-05-21","source":"deezer","total_tracks":12}],
"deezer_artists":[{"id":"399","name":"Radiohead","image_url":"","source":"deezer"}],"deezer_tracks":[]}`

	discoAnswer = `{"albums":[{"album_type":"album","id":"4LFXQ3jRMCw0lLYhqvZT3W","image_url":"https://i.scdn.co/image/tn3","name":"Ternet Ninja 3 (Soundtrack)","release_date":"2025","title":"Ternet Ninja 3 (Soundtrack)","track_count":10,"year":"2025","owned":null}],
"artist_info":{"about":"","image_url":"https://i.scdn.co/image/artist","musicbrainz_id":null},"eps":[],
"singles":[{"album_type":"single","id":"7hmXhdydYrG7UPqvyCH0j1","image_url":"https://i.scdn.co/image/julesne","name":"Julesne","release_date":"2018-11-30","track_count":1}],"source":"spotify"}`
)

type catalogFake struct {
	t       *testing.T
	primary string // SoulSync's primary search source; "" is spotify
	paths   []string
	query   string
}

func (f *catalogFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.paths = append(f.paths, r.Method+" "+r.URL.Path)
	f.query = r.URL.RawQuery
	if r.Header.Get("Authorization") != "Bearer sk_test" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/api/enhanced-search":
		if f.primary == "deezer" {
			_, _ = w.Write([]byte(deezerSearchAnswer))
			return
		}
		_, _ = w.Write([]byte(searchAnswer))
	case r.URL.Path == "/api/album/14879699/tracks":
		_, _ = w.Write([]byte(deezerAnswer))
	case r.URL.Path == "/api/album/999/tracks":
		_, _ = w.Write([]byte(bogusAnswer))
	case r.URL.Path == "/api/album/missingSpotify/tracks":
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error": "Album not found"}`))
	case r.URL.Path == "/api/album/0BIqGyO8QPN16XKQ1e9eD2/tracks":
		_, _ = w.Write([]byte(ternetAnswer))
	case r.URL.Path == "/api/album/1097861387/tracks":
		_, _ = w.Write([]byte(doubleAnswer))
	case r.URL.Path == "/api/album/304074527/tracks":
		_, _ = w.Write([]byte(compilationAnswer))
	case strings.HasPrefix(r.URL.Path, "/api/album/"):
		_, _ = w.Write([]byte(`{"success": false, "error": "Album not found"}`))
	case r.URL.Path == "/api/artist/7lfNtC2f8xbSmyDT5WAOFH/discography":
		_, _ = w.Write([]byte(discoAnswer))
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func catalogRig(t *testing.T) (*Client, *catalogFake) {
	f := &catalogFake{t: t}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return New(srv.URL+"/", "sk_test"), f
}

func TestSearchNamesEachAlbumInItsRealSource(t *testing.T) {
	c, _ := catalogRig(t)
	res, err := c.Search(context.Background(), "ternet ninja")
	if err != nil {
		t.Fatal(err)
	}
	if res.Source != "spotify" || len(res.Albums) != 2 || len(res.Artists) != 1 {
		t.Fatalf("result %+v", res)
	}
	// SoulSync labels its iTunes album answers "spotify": the numeric ID and the
	// iTunes link give them away.
	a := res.Albums[0]
	if a.Source != "itunes" || a.ID != "1615058967" || a.Name != "Ternet Ninja (Soundtrack)" || a.Artist != "Anders Matthesen" ||
		a.Type != "album" || a.ReleaseDate != "2018-12-25" || a.TotalTracks != 6 || !strings.Contains(a.Image, "mzstatic") {
		t.Errorf("first album %+v", a)
	}
	if b := res.Albums[1]; b.Source != "spotify" || b.Type != "single" || b.URL != "https://open.spotify.com/album/0XMKs0tlroeioNAR4l0g1a" {
		t.Errorf("second album %+v", b)
	}
	if ar := res.Artists[0]; ar.Source != "spotify" || ar.ID != "7lfNtC2f8xbSmyDT5WAOFH" || ar.Name != "Magnus Millang" || ar.Image == "" {
		t.Errorf("artist %+v", ar)
	}
}

func TestAlbumTracksReadsTheAlbumAndEveryTrack(t *testing.T) {
	c, f := catalogRig(t)
	a, err := c.AlbumTracks(context.Background(), "spotify", "0BIqGyO8QPN16XKQ1e9eD2")
	if err != nil {
		t.Fatal(err)
	}
	if f.query != "source=spotify" {
		t.Errorf("asked %q", f.query)
	}
	al := a.Album
	if al.Source != "spotify" || al.Name != "Ternet Ninja (Soundtrack)" || al.ArtistID != "7ywx4levGzk6v90WXQToXe" || al.Type != "ep" ||
		al.Image != "https://i.scdn.co/image/big" || al.Label != "Kontra Agency" || al.URL == "" {
		t.Errorf("album %+v", al)
	}
	if len(a.Tracks) != 2 || a.Tracks[0].ID != "3mDgtSrLgSoBgn82UekNro" || a.Tracks[1].Number != 2 || a.Tracks[1].DurationMs != 176450 ||
		len(a.Tracks[1].Artists) != 2 || a.Tracks[1].Artists[1].Name != "Jack Oliver" {
		t.Errorf("tracks %+v", a.Tracks)
	}
}

func TestAlbumTracksOfAMultiDiscAlbumAndACompilation(t *testing.T) {
	c, _ := catalogRig(t)
	a, err := c.AlbumTracks(context.Background(), "itunes", "1097861387")
	if err != nil || a.Tracks[1].Disc != 2 || a.Tracks[1].ID != "2001" || !strings.Contains(a.Album.Image, "3000x3000") {
		t.Errorf("double %+v, %v", a, err)
	}
	comp, err := c.AlbumTracks(context.Background(), "deezer", "304074527")
	if err != nil || comp.Album.Type != "compilation" || comp.Tracks[0].Number != 18 || comp.Tracks[1].Number != 2 || comp.Tracks[1].Disc != 1 {
		t.Errorf("compilation %+v, %v", comp, err)
	}
}

func TestAlbumTracksOfAnUnknownOrBadAlbum(t *testing.T) {
	c, f := catalogRig(t)
	if _, err := c.AlbumTracks(context.Background(), "spotify", "nothere"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown: %v", err)
	}
	n := len(f.paths)
	for _, bad := range [][2]string{{"spotify", "../x"}, {"musicbrainz", "abc"}, {"spotify", ""}} {
		if _, err := c.AlbumTracks(context.Background(), bad[0], bad[1]); !errors.Is(err, ErrNotFound) {
			t.Errorf("%v: %v", bad, err)
		}
	}
	if len(f.paths) != n {
		t.Error("a bad ID must not reach SoulSync")
	}
}

func TestAnAlbumSoulSyncDoesNotHaveIsNotFound(t *testing.T) {
	c, _ := catalogRig(t)
	// Spotify: a 404.
	if _, err := c.AlbumTracks(context.Background(), "spotify", "missingSpotify"); !errors.Is(err, ErrNotFound) {
		t.Errorf("404: %v", err)
	}
	// iTunes and Deezer: a 200 with Discogs' "Unknown Artist" guess.
	for _, src := range []string{"itunes", "deezer"} {
		if a, err := c.AlbumTracks(context.Background(), src, "999"); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s bogus answer: %+v, %v", src, a, err)
		}
	}
}

func TestADeezerAlbumNeedsNoLabelOrLinks(t *testing.T) {
	c, _ := catalogRig(t)
	a, err := c.AlbumTracks(context.Background(), "deezer", "14879699")
	if err != nil {
		t.Fatal(err)
	}
	if a.Album.Name != "OK Computer" || a.Album.Artist != "Radiohead" || a.Album.ArtistID != "399" || a.Album.Label != "" || a.Album.URL != "" ||
		!strings.Contains(a.Album.Image, "1000x1000") || len(a.Tracks) != 1 || a.Tracks[0].ID != "137217782" || a.Tracks[0].Artists[0].Name != "Radiohead" {
		t.Errorf("deezer album %+v", a)
	}
}

func TestSearchReadsTheListsOfAnotherPrimarySource(t *testing.T) {
	c, f := catalogRig(t)
	f.primary = "deezer"
	res, err := c.Search(context.Background(), "ok computer")
	if err != nil {
		t.Fatal(err)
	}
	if res.Source != "deezer" || len(res.Albums) != 1 || res.Albums[0].Source != "deezer" || res.Albums[0].ID != "14879699" ||
		len(res.Artists) != 1 || res.Artists[0].Source != "deezer" {
		t.Errorf("result %+v", res)
	}
}

func TestPickListFallsBackToAnyListWithTheSuffix(t *testing.T) {
	raw := map[string]json.RawMessage{"primary_source": json.RawMessage(`"tidal"`), "x_albums": json.RawMessage(`null`), "other_albums": json.RawMessage(`[{"id":"1"}]`)}
	if got := string(pickList(raw, "tidal", "_albums")); got != `[{"id":"1"}]` {
		t.Errorf("got %s", got)
	}
}

func TestDiscographyGroupsTheArtistsReleases(t *testing.T) {
	c, f := catalogRig(t)
	d, err := c.Discography(context.Background(), "spotify", "7lfNtC2f8xbSmyDT5WAOFH", "Magnus Millang")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.query, "artist_name=Magnus+Millang") || !strings.Contains(f.query, "source=spotify") {
		t.Errorf("asked %q", f.query)
	}
	if d.Image != "https://i.scdn.co/image/artist" || len(d.Albums) != 1 || len(d.Singles) != 1 || len(d.EPs) != 0 {
		t.Fatalf("discography %+v", d)
	}
	if a := d.Albums[0]; a.Source != "spotify" || a.TotalTracks != 10 || a.ReleaseDate != "2025" {
		t.Errorf("album %+v", a)
	}
}

func TestCatalogNeedsSoulSync(t *testing.T) {
	c := New("", "")
	if _, err := c.Search(context.Background(), "x"); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("search: %v", err)
	}
	if _, err := c.AlbumTracks(context.Background(), "spotify", "x"); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("album: %v", err)
	}
}

func TestAWishFromTheCatalogueIsNamedAsSoulSyncNamesIt(t *testing.T) {
	w := Wish{AlbumID: "spotify:7hmXhdydYrG7UPqvyCH0j1", ReleaseID: "7hmXhdydYrG7UPqvyCH0j1", Source: "spotify",
		Cover: "https://i.scdn.co/image/julesne", Album: "Julesne", AlbumArtist: "Magnus Millang", Type: "Single", Date: "2018-11-30", TrackTotal: 1,
		Tracks: []WishTrack{{Recording: "6xgoyeTQWGuc05kKv87DXz", Title: "Julesne", Artist: "Magnus Millang, Jack Oliver", Artists: []string{"Magnus Millang", "Jack Oliver"}, Disc: 1, Number: 1}}}
	d := w.trackData(w.Tracks[0])
	album := d["album"].(map[string]any)
	if d["source"] != "spotify" || d["id"] != "6xgoyeTQWGuc05kKv87DXz" || album["id"] != "7hmXhdydYrG7UPqvyCH0j1" || album["album_type"] != "single" {
		t.Errorf("track data %v", d)
	}
	if as := d["artists"].([]map[string]string); len(as) != 2 || as[1]["name"] != "Jack Oliver" {
		t.Errorf("each artist on their own: %v", d["artists"])
	}
	if imgs := album["images"].([]map[string]any); len(imgs) != 1 || imgs[0]["url"] != "https://i.scdn.co/image/julesne" {
		t.Errorf("cover %v", album["images"])
	}
	if k := w.wishKey(w.Tracks[0]); k != "6xgoyeTQWGuc05kKv87DXz::7hmXhdydYrG7UPqvyCH0j1" {
		t.Errorf("key %q", k)
	}
	// A request stored before the switch still names MusicBrainz and the Cover Art Archive.
	old := Wish{AlbumID: "b1392450-e666-3926-a536-22c65f834433", Album: "OK Computer", AlbumArtist: "Radiohead", Tracks: []WishTrack{{Recording: "r"}}}
	od := old.trackData(old.Tracks[0])
	if od["source"] != "musicbrainz" || !strings.Contains(od["album"].(map[string]any)["images"].([]map[string]any)[0]["url"].(string), "coverartarchive") {
		t.Errorf("old wish %v", od)
	}
}

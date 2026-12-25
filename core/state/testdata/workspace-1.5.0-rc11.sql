-- The decision tables of a workspace that kapi 1.5.0-rc11 made and decided in, as
-- sqlite3 dumps them, without the rows of checkout, which hold a path. The document
-- is Open, Open, Moor the boat., Unload the crates., Sign the list. in English with
-- its translation. Ada approved the first Open and Bo rejected the second (kapi
-- store import). kapi apply approved the third text and rejected the fourth.
CREATE TABLE checkout (
    id   TEXT NOT NULL PRIMARY KEY,
    path TEXT NOT NULL
);
CREATE TABLE state (
			version     INTEGER PRIMARY KEY,
			description TEXT NOT NULL,
			applied_at  TEXT NOT NULL DEFAULT (datetime('now')),
			identity    TEXT NOT NULL DEFAULT ''
		);
INSERT INTO state VALUES(1,'unit working set','2026-12-25 10:12:56','6cbabce7c2f338391b06eb5f3ae1f5d6');
INSERT INTO state VALUES(2,'document identity','2026-12-25 10:12:56','606a470388c23de9ef137d088ce32166');
INSERT INTO state VALUES(3,'unit identity carries its document','2026-12-25 10:12:56','e6e28b3805f2e6477ca237c2c7829a24');
INSERT INTO state VALUES(4,'a document records what it held','2026-12-25 10:12:56','c63c847ebd3f6ef478e61385e29cc2b5');
INSERT INTO state VALUES(5,'the working set records which record it was built from','2026-12-25 10:12:56','8a05a475f5f3027376052df781629199');
INSERT INTO state VALUES(6,'decision ledger and per-checkout view','2026-12-25 10:12:56','cfe8c47299e058af650576dd46b39510');
INSERT INTO state VALUES(7,'document adoptions','2026-12-25 10:12:56','df051d016777acfc0c401d1ba6c2370d');
INSERT INTO state VALUES(8,'the ledger pairs revisions','2026-12-25 10:12:56','43f719e80b9120db4ebbf5362d38183e');
INSERT INTO state VALUES(9,'the verdict times a venue reported','2026-12-25 10:12:56','20c1829d37a282029d9843522e9dba04');
CREATE TABLE state_meta (
    key   TEXT NOT NULL PRIMARY KEY,
    value TEXT NOT NULL
);
INSERT INTO state_meta VALUES('committed.digest:20711830db4e25304018ad580b5b3bb4','ee33421e59878b870cb5189b4d70fca63794acc9aa51deeb68d8d4b5fa535825');
CREATE TABLE unit_decision (
    id           TEXT NOT NULL PRIMARY KEY,
    scope        TEXT NOT NULL DEFAULT '',
    unit         TEXT NOT NULL,
    variant      TEXT NOT NULL,
    content_hash TEXT NOT NULL DEFAULT '',
    target_hash  TEXT NOT NULL DEFAULT '',
    actor        TEXT NOT NULL DEFAULT '',
    origin       TEXT NOT NULL DEFAULT '',
    recorded_at  TEXT NOT NULL,
    revoked      INTEGER NOT NULL DEFAULT 0,
    payload      TEXT NOT NULL
, basis    TEXT NOT NULL DEFAULT '', revision TEXT NOT NULL DEFAULT '');
INSERT INTO unit_decision VALUES('58ffb16cff36c4b3f4a3764c08a9690f9a3caa2b1287e53ee2f8da2d21c8149a','d-fecccc97532467ad','p','nb','ed077f3d8125d60dca1979c7133601bd187d47c73ed9975028f677e49e709942','sha256:9f301baf65ad0432a9c868ee666fa476495f959aef8cf6b5a1b9737d0764d3db','ada','import','2026-12-25T10:12:57.096348000Z',0,'{"unit":"p","variant":"nb","status":"established","targetHash":"sha256:9f301baf65ad0432a9c868ee666fa476495f959aef8cf6b5a1b9737d0764d3db","revision":"r:1974cce729f491ff","basis":"r:13f5d63a856c25aa","decision":{"reviewState":"approved","by":"ada","at":"2026-12-01T09:00:00Z"},"updated":"2026-12-01T09:00:00Z","scope":"d-fecccc97532467ad","contentHash":"ed077f3d8125d60dca1979c7133601bd187d47c73ed9975028f677e49e709942"}','r:13f5d63a856c25aa','r:1974cce729f491ff');
INSERT INTO unit_decision VALUES('301852a55b2c961fc45f82cd9fb432e40a6f1534f45c79be7063f5f4a21708d8','d-fecccc97532467ad','p#2','nb','ed077f3d8125d60dca1979c7133601bd187d47c73ed9975028f677e49e709942','sha256:9f301baf65ad0432a9c868ee666fa476495f959aef8cf6b5a1b9737d0764d3db','bo','import','2026-12-25T10:12:57.096348000Z',0,'{"unit":"p#2","variant":"nb","status":"draft","targetHash":"sha256:9f301baf65ad0432a9c868ee666fa476495f959aef8cf6b5a1b9737d0764d3db","revision":"r:1974cce729f491ff","basis":"r:13f5d63a856c25aa","decision":{"reviewState":"rejected","by":"bo","at":"2026-12-02T09:00:00Z","reasons":["meaning"]},"updated":"2026-12-02T09:00:00Z","scope":"d-fecccc97532467ad","contentHash":"ed077f3d8125d60dca1979c7133601bd187d47c73ed9975028f677e49e709942"}','r:13f5d63a856c25aa','r:1974cce729f491ff');
INSERT INTO unit_decision VALUES('b2866493b39ecda5f4d0fed56c20f7bbc66289725959db071c7904257b9fd870','d-fecccc97532467ad','p#3','nb','13c15f571c114c7188373fed80564a727109382e6093927f521ff63675cd8091','sha256:3783deed3521bad16c6be1e20ef53cae79bd969f6f1a8afe7413c707815ff217','','local','2026-12-25T10:12:57.453808000Z',0,'{"unit":"p#3","variant":"nb","status":"established","targetHash":"sha256:3783deed3521bad16c6be1e20ef53cae79bd969f6f1a8afe7413c707815ff217","revision":"r:a1e2d15b83df5eb3","basis":"r:b6023cb78b427b02","decision":{"reviewState":"approved","at":"2026-12-25T10:12:57Z"},"updated":"2026-12-25T10:12:57Z","scope":"d-fecccc97532467ad","contentHash":"13c15f571c114c7188373fed80564a727109382e6093927f521ff63675cd8091"}','r:b6023cb78b427b02','r:a1e2d15b83df5eb3');
INSERT INTO unit_decision VALUES('a0bf7c672f5bf171bae9f4b2d2976dff49422cf81b867fea37659a93d9f11216','d-fecccc97532467ad','p#4','nb','0cccf1102120bfd81613b2c67dc217c13a33e469e9dfb0d480ec680a4508ab6e','sha256:dabf41aae176e0726bdc3192883df99b68c574dfc38615b4c9ef3578feec7707','','local','2026-12-25T10:12:57.730291000Z',0,'{"unit":"p#4","variant":"nb","status":"draft","targetHash":"sha256:dabf41aae176e0726bdc3192883df99b68c574dfc38615b4c9ef3578feec7707","revision":"r:073cdbc5606618fd","basis":"r:2c3e3dfbed69f9a7","decision":{"reviewState":"rejected","at":"2026-12-25T10:12:57Z","note":"applied with `kapi apply`","reasons":["grammar"]},"updated":"2026-12-25T10:12:57Z","scope":"d-fecccc97532467ad","contentHash":"0cccf1102120bfd81613b2c67dc217c13a33e469e9dfb0d480ec680a4508ab6e"}','r:2c3e3dfbed69f9a7','r:073cdbc5606618fd');
CREATE TABLE unit_view (
    checkout     TEXT NOT NULL,
    scope        TEXT NOT NULL DEFAULT '',
    unit         TEXT NOT NULL,
    variant      TEXT NOT NULL,
    content_hash TEXT NOT NULL DEFAULT '',
    target_hash  TEXT NOT NULL DEFAULT '',
    exported     INTEGER NOT NULL DEFAULT 0, basis    TEXT NOT NULL DEFAULT '', revision TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (checkout, scope, unit, variant)
);
INSERT INTO unit_view VALUES('20711830db4e25304018ad580b5b3bb4','d-fecccc97532467ad','p','nb','ed077f3d8125d60dca1979c7133601bd187d47c73ed9975028f677e49e709942','sha256:9f301baf65ad0432a9c868ee666fa476495f959aef8cf6b5a1b9737d0764d3db',1,'r:13f5d63a856c25aa','r:1974cce729f491ff');
INSERT INTO unit_view VALUES('20711830db4e25304018ad580b5b3bb4','d-fecccc97532467ad','p#2','nb','ed077f3d8125d60dca1979c7133601bd187d47c73ed9975028f677e49e709942','sha256:9f301baf65ad0432a9c868ee666fa476495f959aef8cf6b5a1b9737d0764d3db',1,'r:13f5d63a856c25aa','r:1974cce729f491ff');
INSERT INTO unit_view VALUES('20711830db4e25304018ad580b5b3bb4','d-fecccc97532467ad','p#3','nb','13c15f571c114c7188373fed80564a727109382e6093927f521ff63675cd8091','sha256:3783deed3521bad16c6be1e20ef53cae79bd969f6f1a8afe7413c707815ff217',0,'r:b6023cb78b427b02','r:a1e2d15b83df5eb3');
INSERT INTO unit_view VALUES('20711830db4e25304018ad580b5b3bb4','d-fecccc97532467ad','p#4','nb','0cccf1102120bfd81613b2c67dc217c13a33e469e9dfb0d480ec680a4508ab6e','sha256:dabf41aae176e0726bdc3192883df99b68c574dfc38615b4c9ef3578feec7707',0,'r:2c3e3dfbed69f9a7','r:073cdbc5606618fd');
CREATE TABLE document (
    checkout TEXT NOT NULL,
    key      TEXT NOT NULL,
    path     TEXT NOT NULL,
    content  TEXT NOT NULL DEFAULT '[]',
    PRIMARY KEY (checkout, key)
);
CREATE TABLE document_adoption (
    key      TEXT NOT NULL PRIMARY KEY,
    id       TEXT NOT NULL DEFAULT '',
    path     TEXT NOT NULL,
    digest   TEXT NOT NULL DEFAULT '',
    content  TEXT NOT NULL DEFAULT '[]',
    first_at TEXT NOT NULL,
    at       TEXT NOT NULL
);
CREATE TABLE venue_verdict_time (
    venue      TEXT NOT NULL,
    item       TEXT NOT NULL,
    unit       TEXT NOT NULL,
    variant    TEXT NOT NULL,
    verdict_at TEXT NOT NULL,
    PRIMARY KEY (venue, item, unit, variant)
);
CREATE INDEX unit_decision_pairing
    ON unit_decision(scope, unit, variant, content_hash, target_hash, basis, revision, recorded_at);

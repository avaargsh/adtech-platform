\set ON_ERROR_STOP on
-- Disposable registry DB, separate from all financial schemas.
INSERT INTO adtech_config.snapshot(tenant_id,version,canonical_bytes)
 SELECT t,'sha256:'||encode(sha256(b),'hex'),b FROM
 (VALUES ('pub-test',convert_to('first','UTF8')),('pub-test',convert_to('second','UTF8')),('other-test',convert_to('third','UTF8'))) v(t,b);
SET ROLE adtech_config_publisher;
DO $$
DECLARE a text:='sha256:'||encode(sha256(convert_to('first','UTF8')),'hex');
 b text:='sha256:'||encode(sha256(convert_to('second','UTF8')),'hex');
 c text:='sha256:'||encode(sha256(convert_to('third','UTF8')),'hex');
BEGIN
 IF adtech_config.request_publication('pub-test','op-1',0,a)<>1 THEN RAISE EXCEPTION 'first generation'; END IF;
 IF adtech_config.request_publication('pub-test','op-1',0,a)<>1 THEN RAISE EXCEPTION 'first replay'; END IF;
 IF adtech_config.request_publication('pub-test','op-2',1,b)<>2 THEN RAISE EXCEPTION 'second generation'; END IF;
 IF adtech_config.request_publication('pub-test','op-1',0,a)<>1 THEN RAISE EXCEPTION 'historical replay'; END IF;
 BEGIN
  PERFORM adtech_config.request_publication('pub-test','op-1',0,b);
  RAISE EXCEPTION 'accepted conflicting operation';
 EXCEPTION WHEN unique_violation THEN NULL; END;
 BEGIN
  PERFORM adtech_config.request_publication('pub-test','op-stale',1,a);
  RAISE EXCEPTION 'accepted stale generation';
 EXCEPTION WHEN serialization_failure THEN NULL; END;
 BEGIN
  PERFORM adtech_config.request_publication('pub-test','op-cross',2,c);
  RAISE EXCEPTION 'accepted cross-tenant version';
 EXCEPTION WHEN foreign_key_violation THEN NULL; END;
 IF adtech_config.request_publication('pub-test','op-3',2,a)<>3 THEN RAISE EXCEPTION 'rollback intent must advance generation'; END IF;
END $$;
RESET ROLE;
SET ROLE adtech_config_reader;
DO $$
DECLARE g bigint; v text;
BEGIN
 SELECT generation,version INTO g,v FROM adtech_config.read_desired_publication('pub-test');
 IF g IS DISTINCT FROM 3 OR v IS DISTINCT FROM 'sha256:'||encode(sha256(convert_to('first','UTF8')),'hex') THEN
  RAISE EXCEPTION 'wrong desired pointer';
 END IF;
 IF EXISTS(SELECT 1 FROM adtech_config.read_desired_publication('other-test')) THEN RAISE EXCEPTION 'unexpected desired pointer'; END IF;
 BEGIN
  PERFORM adtech_config.request_publication('pub-test','no',3,v);
  RAISE EXCEPTION 'reader can publish';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
END $$;
RESET ROLE;
DO $$
BEGIN
 IF (SELECT count(*) FROM adtech_config.publication_intent WHERE tenant_id='pub-test')<>3 THEN RAISE EXCEPTION 'unexpected intent count'; END IF;
 BEGIN
  UPDATE adtech_config.publication_intent SET version=version WHERE tenant_id='pub-test';
  RAISE EXCEPTION 'intent mutation accepted';
 EXCEPTION WHEN check_violation THEN NULL; END;
END $$;
-- Independent connections race on a fresh tenant after this fixture.
INSERT INTO adtech_config.snapshot(tenant_id,version,canonical_bytes)
 SELECT 'pub-race','sha256:'||encode(sha256(b),'hex'),b FROM (VALUES(convert_to('race-a','UTF8')),(convert_to('race-b','UTF8'))) v(b);

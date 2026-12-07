\set ON_ERROR_STOP on
DO $$
BEGIN
 IF adtech_budget.reclaim_unissued_reservation('unissued-old','a','i') IS DISTINCT FROM 'untracked' THEN RAISE EXCEPTION 'historical reservation reclaimed'; END IF;
 IF adtech_budget.reclaim_unissued_reservation('unissued-new','fresh','i') IS DISTINCT FROM 'active' THEN RAISE EXCEPTION 'fresh reservation reclaimed'; END IF;
 IF adtech_budget.reclaim_unissued_reservation('unissued-new','authorized','i') IS DISTINCT FROM 'authorized' THEN RAISE EXCEPTION 'authorized reservation reclaimed'; END IF;
 IF adtech_budget.reclaim_unissued_reservation('unissued-new','aged','i') IS DISTINCT FROM 'released' THEN RAISE EXCEPTION 'aged reservation not reclaimed'; END IF;
 IF adtech_budget.reclaim_unissued_reservation('unissued-new','aged','i') IS DISTINCT FROM 'released' THEN RAISE EXCEPTION 'replay not idempotent'; END IF;
 IF adtech_budget.reclaim_unissued_reservation('unissued-new','released','i') IS DISTINCT FROM 'released' THEN RAISE EXCEPTION 'released state not preserved'; END IF;
 BEGIN
  PERFORM adtech_budget.reclaim_unissued_reservation('unissued-new','missing','i');
  RAISE EXCEPTION 'missing reservation accepted';
 EXCEPTION WHEN check_violation THEN NULL; END;
 BEGIN
  PERFORM adtech_budget.authorize_policy_delivery('unissued-new','fresh','i');
  RAISE EXCEPTION 'reclaimer can issue';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
 BEGIN
  UPDATE adtech_budget.candidate_reservation_clock SET recorded_at=clock_timestamp() WHERE tenant_id='unissued-new';
  RAISE EXCEPTION 'reclaimer can modify clock';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
END $$;

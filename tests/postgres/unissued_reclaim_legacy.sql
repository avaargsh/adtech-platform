\set ON_ERROR_STOP on
-- Disposable CI only. Prior to 0011, construct a historical untracked reservation.
INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano)
 VALUES ('unissued-old','c','USD',100);
SELECT adtech_budget.record_auction_decision('unissued-old','a','i','USD',1,'cfg','dsp','bid','c','v1',100);
SELECT adtech_budget.reserve_candidate('unissued-old','c','a','i','USD',100,'v1','dsp','bid');

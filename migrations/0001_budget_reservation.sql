-- M2 candidate: single PostgreSQL authority, fixed nano-currency units.
-- One micro-currency CPM / 1000 impressions equals one nano-currency unit.
-- No consume/billing operation until an atomic ledger and outbox exist.
BEGIN;
CREATE SCHEMA adtech_budget;
CREATE TABLE adtech_budget.account (
  tenant_id text NOT NULL CHECK (tenant_id <> ''),
  campaign_id text NOT NULL CHECK (campaign_id <> ''),
  currency text NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
  limit_nano bigint NOT NULL CHECK (limit_nano >= 0),
  reserved_nano bigint NOT NULL DEFAULT 0 CHECK (reserved_nano >= 0),
  consumed_nano bigint NOT NULL DEFAULT 0 CHECK (consumed_nano >= 0),
  PRIMARY KEY (tenant_id,campaign_id),
  UNIQUE (tenant_id,campaign_id,currency),
  CHECK (consumed_nano <= limit_nano AND reserved_nano <= limit_nano-consumed_nano)
);
CREATE TABLE adtech_budget.reservation (
  tenant_id text NOT NULL,
  campaign_id text NOT NULL,
  auction_id text NOT NULL CHECK (auction_id <> ''),
  impression_id text NOT NULL CHECK (impression_id <> ''),
  currency text NOT NULL,
  amount_nano bigint NOT NULL CHECK (amount_nano > 0),
  contract_version text NOT NULL CHECK (contract_version <> ''),
  state text NOT NULL DEFAULT 'reserved' CHECK (state IN ('reserved','released')),
  PRIMARY KEY (tenant_id,auction_id,impression_id),
  FOREIGN KEY (tenant_id,campaign_id,currency)
    REFERENCES adtech_budget.account(tenant_id,campaign_id,currency)
);

-- All transitions lock account first. Concurrent cross-campaign attempts with
-- the same reservation identity fail at the unique constraint and roll back.
-- A released exact replay returns 'released'; it never reserves again.
CREATE FUNCTION adtech_budget.reserve(
  p_tenant text,p_campaign text,p_auction text,p_impression text,
  p_currency text,p_amount bigint,p_contract text
) RETURNS text LANGUAGE plpgsql AS $$
DECLARE
  a adtech_budget.account%ROWTYPE;
  r adtech_budget.reservation%ROWTYPE;
BEGIN
  IF p_tenant IS NULL OR p_tenant='' OR p_campaign IS NULL OR p_campaign=''
    OR p_auction IS NULL OR p_auction='' OR p_impression IS NULL OR p_impression=''
    OR p_currency IS NULL OR p_amount IS NULL OR p_amount<=0
    OR p_contract IS NULL OR p_contract='' THEN
    RAISE EXCEPTION 'invalid reservation' USING ERRCODE='23514';
  END IF;
  SELECT * INTO STRICT a FROM adtech_budget.account
    WHERE tenant_id=p_tenant AND campaign_id=p_campaign FOR UPDATE;
  IF a.currency<>p_currency THEN
    RAISE EXCEPTION 'currency mismatch' USING ERRCODE='23514';
  END IF;
  SELECT * INTO r FROM adtech_budget.reservation
    WHERE tenant_id=p_tenant AND auction_id=p_auction AND impression_id=p_impression;
  IF FOUND THEN
    IF r.campaign_id<>p_campaign OR r.currency<>p_currency
      OR r.amount_nano<>p_amount OR r.contract_version<>p_contract THEN
      RAISE EXCEPTION 'reservation identity conflict' USING ERRCODE='23505';
    END IF;
    RETURN r.state;
  END IF;
  IF p_amount>a.limit_nano-a.consumed_nano-a.reserved_nano THEN
    RETURN 'insufficient';
  END IF;
  INSERT INTO adtech_budget.reservation
    (tenant_id,campaign_id,auction_id,impression_id,currency,amount_nano,contract_version)
    VALUES (p_tenant,p_campaign,p_auction,p_impression,p_currency,p_amount,p_contract);
  UPDATE adtech_budget.account SET reserved_nano=reserved_nano+p_amount
    WHERE tenant_id=p_tenant AND campaign_id=p_campaign;
  RETURN 'reserved';
END $$;

CREATE FUNCTION adtech_budget.release(
  p_tenant text,p_campaign text,p_auction text,p_impression text
) RETURNS text LANGUAGE plpgsql AS $$
DECLARE
  a adtech_budget.account%ROWTYPE;
  r adtech_budget.reservation%ROWTYPE;
BEGIN
  SELECT * INTO STRICT a FROM adtech_budget.account
    WHERE tenant_id=p_tenant AND campaign_id=p_campaign FOR UPDATE;
  SELECT * INTO STRICT r FROM adtech_budget.reservation
    WHERE tenant_id=p_tenant AND campaign_id=p_campaign
      AND auction_id=p_auction AND impression_id=p_impression;
  IF r.state='released' THEN RETURN 'released'; END IF;
  IF r.amount_nano>a.reserved_nano THEN
    RAISE EXCEPTION 'inconsistent reservation' USING ERRCODE='23514';
  END IF;
  UPDATE adtech_budget.reservation SET state='released'
    WHERE tenant_id=p_tenant AND auction_id=p_auction AND impression_id=p_impression;
  UPDATE adtech_budget.account SET reserved_nano=reserved_nano-r.amount_nano
    WHERE tenant_id=p_tenant AND campaign_id=p_campaign;
  RETURN 'released';
END $$;
COMMIT;

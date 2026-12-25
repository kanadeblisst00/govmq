-- Executed only for v6/v7 (v6 applies v7 index DDL first), in the bootstrap transaction with all writers stopped.
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM (SELECT (really_price*100)::bigint::text || '-' || type::text AS price,
                              order_id AS oid FROM pay_order WHERE state=0) pending
        FULL JOIN tmp_price saved USING (price,oid)
        WHERE pending.oid IS NULL OR saved.oid IS NULL
    ) THEN
        RAISE EXCEPTION 'pending_amount_mismatch' USING ERRCODE='P8001';
    END IF;
    IF EXISTS (SELECT 1 FROM pay_order WHERE order_id IS NULL OR order_id='' OR pay_id IS NULL OR pay_id=''
        OR product_name IS NULL OR product_name='' OR param IS NULL OR notify_url IS NULL OR return_url IS NULL
        OR pay_url IS NULL OR pay_url='' OR state NOT IN (-1,0,1,2)
        OR NOT (price BETWEEN 0.01 AND 99999999.99 AND really_price BETWEEN 0.01 AND 99999999.99))
        OR EXISTS (SELECT 1 FROM pay_qrcode WHERE pay_url IS NULL OR pay_url='' OR NOT (price BETWEEN 0.01 AND 99999999.99)) THEN
        RAISE EXCEPTION 'incomplete_order' USING ERRCODE='P8002';
    END IF;
    IF EXISTS (SELECT 1 FROM pay_order o LEFT JOIN notify_job j ON j.order_pk=o.id
               WHERE (o.state IN (-1,0) AND j.order_pk IS NOT NULL)
                  OR (o.state=1 AND j.status<>'sent')
                  OR (o.state=2 AND (j.order_pk IS NULL OR j.status NOT IN ('pending','sending','failed')))
                  OR j.attempts<0) THEN
        RAISE EXCEPTION 'missing_notification' USING ERRCODE='P8003';
    END IF;
END $$;

-- Keep the cutover snapshot out of the live namespace. Do not overwrite a prior archive.
CREATE SCHEMA govmq_v7_archive;
ALTER TABLE tmp_price SET SCHEMA govmq_v7_archive;
CREATE TABLE govmq_v7_archive.order_ip AS SELECT id, order_id, ip FROM pay_order;
ALTER TABLE pay_order
    ALTER COLUMN order_id SET NOT NULL,
    ALTER COLUMN pay_id SET NOT NULL,
    ALTER COLUMN product_name SET NOT NULL,
    ALTER COLUMN param SET NOT NULL,
    ALTER COLUMN notify_url SET NOT NULL,
    ALTER COLUMN return_url SET NOT NULL,
    ALTER COLUMN pay_url SET NOT NULL,
    DROP COLUMN ip;
ALTER TABLE pay_order VALIDATE CONSTRAINT ck_order_positive_amount;
ALTER TABLE pay_qrcode ALTER COLUMN pay_url SET NOT NULL;
INSERT INTO setting(vkey,vvalue) VALUES ('e_encryption','ssl') ON CONFLICT DO NOTHING;

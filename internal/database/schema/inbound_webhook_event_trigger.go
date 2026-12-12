package schema

// TrackInboundWebhookEventChangesFunction returns the trigger function that writes a timeline
// entry for an inbound webhook event. A new workspace (internal/database/init.go) and a migrated
// one (v56) run the same statement.
func TrackInboundWebhookEventChangesFunction() string {
	return `CREATE OR REPLACE FUNCTION track_inbound_webhook_event_changes()
		RETURNS TRIGGER AS $$
		DECLARE
			changes_json JSONB := '{}'::jsonb;
			entity_id_value VARCHAR(255);
			kind_value VARCHAR(50);
		BEGIN
			-- A deferral is kept for the sender warm-up only: no timeline entry, so nothing that
			-- listens to the timeline (outgoing webhooks, flows, segments) sees it.
			IF NEW.type = 'deferred' THEN
				RETURN NEW;
			END IF;

			-- Use message_id if available, otherwise use inbound webhook event id
			entity_id_value := COALESCE(NEW.message_id, NEW.id::text);

			-- Reply / auto-reply events get dedicated timeline kinds so automations
			-- can react to them (stop-on-reply); other inbound events keep the generic kind.
			IF NEW.type = 'reply' THEN
				kind_value := 'email.replied';
			ELSIF NEW.type = 'auto_reply' THEN
				kind_value := 'email.auto_reply';
			ELSE
				kind_value := 'insert_inbound_webhook_event';
			END IF;

			changes_json := jsonb_build_object('type', jsonb_build_object('new', NEW.type), 'source', jsonb_build_object('new', NEW.source));
			IF NEW.bounce_type IS NOT NULL AND NEW.bounce_type != '' THEN changes_json := changes_json || jsonb_build_object('bounce_type', jsonb_build_object('new', NEW.bounce_type)); END IF;
			IF NEW.bounce_category IS NOT NULL AND NEW.bounce_category != '' THEN changes_json := changes_json || jsonb_build_object('bounce_category', jsonb_build_object('new', NEW.bounce_category)); END IF;
			IF NEW.bounce_diagnostic IS NOT NULL AND NEW.bounce_diagnostic != '' THEN changes_json := changes_json || jsonb_build_object('bounce_diagnostic', jsonb_build_object('new', NEW.bounce_diagnostic)); END IF;
			IF NEW.complaint_feedback_type IS NOT NULL AND NEW.complaint_feedback_type != '' THEN changes_json := changes_json || jsonb_build_object('complaint_feedback_type', jsonb_build_object('new', NEW.complaint_feedback_type)); END IF;
			INSERT INTO contact_timeline (email, operation, entity_type, kind, entity_id, changes, created_at)
			VALUES (NEW.recipient_email, 'insert', 'inbound_webhook_event', kind_value, entity_id_value, changes_json, CURRENT_TIMESTAMP);
			RETURN NEW;
		END;
		$$ LANGUAGE plpgsql;`
}

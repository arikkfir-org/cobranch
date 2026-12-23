-- Review replies: a review may carry replies to threads already open in its branch's chat, which its transaction posts
-- with it (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/reviews.mdx, "Replies sent with a
-- review").
-- +goose Up

-- The review that sent a message as its reply to the thread; null for a message posted on its own, for a review's
-- comment, whose thread names the review instead, and once the review is gone, when the reply stays in its thread.
ALTER TABLE chat_messages ADD COLUMN review_id uuid REFERENCES reviews (id) ON DELETE SET NULL;
CREATE INDEX chat_messages_review ON chat_messages (review_id) WHERE review_id IS NOT NULL;

-- +goose Down
-- Rolling back keeps the replies in their threads, no longer tied to their reviews.
DROP INDEX chat_messages_review;
ALTER TABLE chat_messages DROP COLUMN review_id;

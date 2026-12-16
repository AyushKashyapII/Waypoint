# Decisions

One entry per design decision, newest at the bottom. Each entry: date, the
decision, the alternatives considered, and why (with measurements when there
are any).

<!--
## YYYY-MM-DD: Title
Decision:
Alternatives:
Why:
-->

## 2026-12-16: Tenant size distribution for the synthetic multi-tenant dataset

Decision:
  Assign rows to ~1,000 tenants with a Zipf distribution, exponent s = 1.2
  (tenant of rank r gets a share proportional to 1 / r^1.2). The exponent is a
  gendata flag (-zipf-s) and the generator uses a fixed random seed. Tenant
  assignment is random and independent of the vectors.

  Expected sizes for 1,000,000 rows:
    rank 1: ~230,640 rows (23%)    rank 10: ~14,552
    rank 100: ~918                 rank 1000: ~58
    366 tenants under 100 rows, none under 10.

  Queries are sampled by tenant size bucket (small < 1,000 rows,
  medium 1,000-10,000, large > 10,000) so each bucket is represented, rather
  than distorting the data to get more small-tenant queries.

Alternatives:
  - Zipf s = 1.0: standard, but the largest tenant is only 13% and the
    smallest is 134 rows (0.013%), so neither the post-filter region nor the
    very small tenants where post-filtering fails worst are covered.
  - Zipf plus a forced group of tiny tenants (e.g. 100 tenants with 5-50 rows):
    covers the tail, but it is a hand-made rule that is hard to defend in a
    benchmark against another system, and it creates tenants smaller than
    k = 10, which complicates scoring.

Why:
  s = 1.2 covers selectivities from ~23% down to ~0.006% with one standard,
  easy-to-explain parameter, includes hundreds of small tenants (the headline
  failure case), and avoids tenants smaller than k. Rerunning with s = 1.0 is a
  planned sensitivity check, so results do not hinge on this choice.

Prediction (to check in Phase 5):
  Because tenants are independent of vector position, default pgvector
  (ef_search = 40) should return about 40 x (tenant share) matching rows, so it
  should fail to return 10 results for nearly every tenant except the largest.

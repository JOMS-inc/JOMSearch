# Branching Strategy

**Created:** 21. sep. 2026

**Last revised:** 28. dec. 2026

## What we do today

- Every change is made on a short-lived branch and merged to `main` through a pull request. There is no `develop` branch: all our pull requests have targeted `main`.
- A merge to `main` is deployed to production by CD (see [deployment.md](deployment.md)).
- Branch names say what kind of change it is: `feature/`, `bugfix/`, `hotfix/`, `docs/` or `chore/`.
- Releases are tags on `main`, not `release/` branches.

This is closer to GitHub Flow than to GitFlow, which is what we first decided on.

## Our original decision (21. sep. 2026)

**What version control stragety did you choose and how did you actually do it/enforce it?**
We have decided to use GitFlow as our branching strategy. We were already losely following the structure but have now adopted "develop" that serves as an integration branch for features. Besides that, we will integrate a naming convention for our branches, being: **feature/, release/, hotfix/, bugfix/**.

**Why did your group choose the one you did? Why did you not choose others?**
We already worked with a similar stragety, so the transition would be easier and more clean. The reason we didn't choose others is convenience and simplicity.

**What advantages and disatvantages did you run into during the course?**

TBC

## Branch protection rules

One ruleset, "Main cannot receive direct pushes", protects `main`:

- Changes must go through a pull request. No approval is required, but review comments must be resolved.
- The CI jobs `go`, `docker`, `e2e` and `hadolint` must pass before a merge. `e2e` and `hadolint` were added on 24. dec. 2026.
- `main` can't be force pushed or deleted.

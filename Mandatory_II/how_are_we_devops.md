# How are we DevOps

There are many ways to be DevOps and analyze how a team is being DevOps.

## CALMS

The first way we have analyzed it, is through CALMS:

**CULTURE**:

Pros

1. We do not blame eachother for mistakes, as we have collective ownership of the code, which promotes psychological safety.

2. As a team, we have a shared goal.

3. We are trying new technologies and therefore reflect on how we use and implement it.

4. We are both Dev and Ops. We know it's mandatory for the project, but it's still being DevOps in the literal sense of the word.

Cons

1. We make Claude do some of the work, and then we neglect to learn and improve from the assistance. Heavy use of AI makes it hard for everyone to own the system.

2. Limited continuous improvement. Reflection happens on mandatory milestones rather than an ongoing practice.

**AUTOMATION**:

Pros

1. Pre-push hook.

2. CI/CD/CD pipeline and automated testing.

3. Cron jobs as database backup and a crawler.

4. Monitoring through Prometheus and previously Postman(needs to be migrated).

Cons

1. Backups sits on the same VM.

2. The VM is set up by hand, so theres no terraform and setup script.

3. No alerts on metrics.

4. No automatic dependency updates.

5. No automatic cert renewal.

**LEAN**:

Pros

1. We have small batches.

2. Focus on a minimum viable solution.

3. Fast feedback.

Cons

1. No parallel work. We're all working on the same task together.

2. We say we want to push to a develop branch, but we don't.

**MEASUREMENTS**:

Pros

1. Lot's of metrics.

Cons

1. We measure without using the data.

**SHARING**:

Pros

1. Sharing is caring.

2. Different .md files with reflections and comments.

3. We have multiple open communication channels. Teams, Discord and messenger.

Cons

1. We do not break down silos very well.

2. Outdated documentation.

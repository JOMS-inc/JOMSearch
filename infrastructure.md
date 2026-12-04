# Infrastructure (Terraform)

The course requires everything to run on our own VMs, with no managed services. So Postgres moves from Neon into a container on the app VM, and Prometheus + Grafana move to their own monitoring VM, created by Terraform in `infra/terraform`. The monitoring VM also takes the nightly database backups.

```
                internet
                   │ 80/443
   ┌───────────────▼────────────────┐  gutsVNET 10.0.0.0/16
   │ guts (app VM) 10.0.0.4         │  B2ats v2, P6 disk
   │ nginx, search-api, crawler,    │
   │ postgres (container)           │
   └──▲──────────▲───────────┬──────┘
      │ :2112    │ :5432     │ :3000 (nginx → /grafana/), :22 (ssh -J guts)
      │ scrape   │ pg_dump   ▼
   ┌──┴──────────┴──────────────────┐  backendSubnet 10.0.1.0/24 (backendNSG)
   │ jomsearch-monitoring 10.0.1.20 │  B2pts v2 (ARM), P6 disk, no public IP
   │ Prometheus, Grafana, backups   │
   └────────────────────────────────┘
```

## Why this split

- **Postgres stays next to the app.** That's one VM fewer, and moving Prometheus/Grafana off `guts` frees the ~512 MB they were capped at, which Postgres can now use.
- **Monitoring on its own VM.** If the app VM falls over, the dashboards still show what happened.
- **Backups on the monitoring VM.** A dump on the same disk as the database doesn't survive losing that disk or VM. The monitoring VM **pulls** the dump (`pg_dump` over the private network as a read-only `backup` role) instead of the app VM pushing it. So the app VM holds no credentials for the backup VM, and an attacker on the app VM can't delete the backups.

## Free tier

Azure free services include B1s, B2pts v2 and B2ats v2 VMs (750 h/month) and two 64 GB P6 Premium SSDs.

- `guts` is a B2ats v2 on one P6 disk. The monitoring VM is a B2pts v2 (ARM) on the second P6.
- Microsoft's page says the 750 hours are "in any combination", so two VMs running all month may exceed the pool. Check *Cost Management → Free services* after the first week.
- The monitoring VM has **no public IP**. You SSH to it through `guts` as a jump host (`ssh -J guts adminuser@10.0.1.20`), and it reaches the internet through Azure's default outbound access. Set `monitoring_public_ip = true` if that ever breaks (~3.65 USD/month).

## What Terraform manages

Everything in Azure for JOMSearch:

- **The app VM `guts`** with its resource group, VNet, subnet, NSG, public IP and NIC (`app.tf`). These were created by hand with `az vm create` before we used Terraform. On 2026-12-04 they were adopted with `import` blocks (`imports.tf`). We let `terraform plan -generate-config-out` draft the code, then cleaned it up until the plan said **8 to import, 0 to change, 0 to destroy**, so the import changed nothing in Azure. Pitfalls we hit, each of which would have made Terraform *replace* a resource:
  - The VM's `admin_ssh_key` is the RSA key `az vm create` generated, not the keys we log in with (those were added to `authorized_keys` later). Changing it replaces the VM, so it is kept as-is.
  - The VNet must not list its subnets inline, or Terraform deletes every subnet not listed (here: `backendSubnet`).
  - Azure ignores case in names, Terraform does not: the resource group is `guts`, but the monitoring resources were created with `GUTS` and keep that spelling (`local.backend_rg_name`).
- **The monitoring VM** with the backend subnet, its NSG and NIC (`network.tf`, `monitoring.tf`).
- `prevent_destroy` guards the resource group, the app VM and its public IP (the DNS record for jomsearch.dk points at it), so a careless `terraform destroy` fails instead of taking the site down.
- **First boot of the monitoring VM:** cloud-init (`infra/terraform/cloud-init/monitoring.yaml.tftpl`) installs Docker, clones this repo and starts `infra/monitoring/docker-compose.yml`. cloud-init only runs once, so later edits to it are ignored by Terraform (`ignore_changes`) instead of rebuilding the VM; the Prometheus/Grafana config lives in git (`git pull` on the VM picks it up).

What Terraform does *not* do is the software on the app VM: Docker, nginx, certbot and the compose stack are deployed by CD.

## Firewall (backendNSG)

| From | To | Port | Why |
|---|---|---|---|
| app VM | monitoring VM | 22 | SSH via jump host |
| app VM | monitoring VM | 3000 | nginx proxies `/grafana/` |
| rest of the VNet | – | all | denied (overrides Azure's default allow-VNet rule) |

The monitoring VM reaches the app VM on 2112 (metrics) and 5432 (backup). The app VM's NSG allows VNet traffic and has no internet rule for those ports, so they're private.

## Running it

```sh
cd infra/terraform
cp terraform.tfvars.example terraform.tfvars   # subscription_id, grafana_admin_password
az login
terraform init && terraform plan && terraform apply
terraform output -raw backup_role_sql            # run once in Postgres on guts
```

The state file is local and gitignored, because it contains the generated passwords. Only one person should run `apply`.

## Cutover (done 2026-12-04)

1. `terraform apply` created the monitoring VM. cloud-init installed Docker and started Prometheus + Grafana without a public IP (outbound access works).
2. On the app VM: started the `db` container, stopped the app, copied Neon into it with `pg_dump`/`pg_restore`, pointed `DATABASE_URL` at `db:5432` and started the app (under a minute of downtime, see database.md).
3. Copied the `prometheus-data` and `grafana-data` volumes to the monitoring VM, so the semester's graphs and Grafana's login are kept. The old volumes are still on the app VM (`jomsearch_prometheus-data`, `jomsearch_grafana-data`) as a fallback, and can be removed with `docker volume rm` once we trust the new VM.
4. Created the `backup` role (`terraform output -raw backup_role_sql`) and ran the backup job once by hand.

The monitoring VM was first cloned from the `feature/terraform-vms` branch. After the merge it was switched to `main` (`git fetch origin main && git checkout -B main FETCH_HEAD`).

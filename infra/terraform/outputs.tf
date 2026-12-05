output "ssh_command" {
  value = (var.monitoring_public_ip
    ? "ssh ${var.admin_username}@${azurerm_public_ip.monitoring[0].ip_address}"
  : "ssh -J guts ${var.admin_username}@${var.monitoring_private_ip}")
}

output "app_private_ip" {
  description = "Looked up from the existing app VM. Prometheus scrapes <this>:2112 and backs up <this>:5432"
  value       = local.app_private_ip
}

# terraform output -raw backup_role_sql | ssh guts 'cd ~/JOMSearch && docker compose -f docker-compose.prod.yml exec -T db psql -U jomsearch jomsearch'
output "backup_role_sql" {
  description = "Run once in the app's Postgres to create the read-only role the backup job logs in as"
  value       = <<-SQL
    CREATE ROLE backup LOGIN PASSWORD '${random_password.backup.result}';
    GRANT pg_read_all_data TO backup;
  SQL
  sensitive   = true
}

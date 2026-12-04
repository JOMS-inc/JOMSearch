variable "subscription_id" {
  description = "Azure subscription ID (az account show --query id -o tsv)"
  type        = string
}

# The app VM, its resource group and VNet were created by hand with the az CLI
# before we used Terraform. They are only read here (data sources), never
# managed, so `terraform destroy` can not take down the running site.
variable "resource_group_name" {
  description = "Existing resource group that holds the app VM"
  type        = string
  default     = "GUTS"
}

variable "vnet_name" {
  description = "Existing VNet of the app VM. The monitoring VM joins it so they talk over private IPs"
  type        = string
  default     = "gutsVNET"
}

variable "app_nic_name" {
  description = "NIC of the app VM, used to look up its private IP for firewall rules"
  type        = string
  default     = "gutsVMNic"
}

variable "backend_subnet_prefix" {
  description = "New subnet for the monitoring VM (the app VM is in 10.0.0.0/24)"
  type        = string
  default     = "10.0.1.0/24"
}

# Fixed, so the nginx and SSH config do not change if the VM is recreated.
variable "monitoring_private_ip" {
  type    = string
  default = "10.0.1.20"
}

# Azure free services cover B1s, B2pts v2 and B2ats v2. The app VM already is
# a B2ats v2, so this one is the ARM-based B2pts v2 (2 vCPU, 1 GB). Prometheus,
# Grafana and Postgres all publish arm64 images.
variable "monitoring_vm_size" {
  type    = string
  default = "Standard_B2pts_v2"
}

# The free services include two 64 GB P6 Premium SSDs. The app VM's OS disk is
# one of them, this is the other. A smaller disk would be billed as a
# different tier, not be cheaper.
variable "os_disk_type" {
  type    = string
  default = "Premium_LRS"
}

variable "os_disk_size_gb" {
  type    = number
  default = 64
}

# The same password as the Grafana that ran on the app VM (GF_SECURITY_ADMIN_PASSWORD
# in ~/JOMSearch/.env there), because its data volume is moved over. Grafana
# only uses it when it creates the admin user, on a fresh volume.
variable "grafana_admin_password" {
  type      = string
  sensitive = true
}

variable "admin_username" {
  type    = string
  default = "adminuser"
}

variable "ssh_public_key_path" {
  description = "Public key installed for admin_username. Password login is disabled"
  type        = string
  default     = "~/.ssh/id_ed25519.pub"
}

# Without a public IP the VM is only reachable through the app VM
# (ssh -J guts adminuser@10.0.1.20). That is free and leaves nothing exposed.
# Outbound internet (apt, Docker images) still works through Azure's default
# outbound access. Set to true if that ever stops working (~3.65 USD/month).
variable "monitoring_public_ip" {
  type    = bool
  default = false
}

variable "admin_source_cidrs" {
  description = "Who may SSH directly, only used when monitoring_public_ip = true"
  type        = list(string)
  default     = ["0.0.0.0/0"]
}

variable "repo_url" {
  description = "Public repo the monitoring VM clones its Prometheus/Grafana config from"
  type        = string
  default     = "https://github.com/JOMS-inc/JOMSearch.git"
}

variable "repo_ref" {
  description = "Branch the monitoring VM checks out on first boot"
  type        = string
  default     = "main"
}

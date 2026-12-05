# Password for a read-only `backup` role in the app's Postgres, used by the
# nightly pg_dump on this VM. No special characters, so it works unescaped in
# a connection string.
resource "random_password" "backup" {
  length  = 32
  special = false
}

resource "azurerm_public_ip" "monitoring" {
  count               = var.monitoring_public_ip ? 1 : 0
  name                = "jomsearch-monitoring-ip"
  location            = local.location
  resource_group_name = local.backend_rg_name
  allocation_method   = "Static"
  sku                 = "Standard"
}

resource "azurerm_network_interface" "monitoring" {
  name                = "jomsearch-monitoring-nic"
  location            = local.location
  resource_group_name = local.backend_rg_name

  ip_configuration {
    name                          = "internal"
    subnet_id                     = azurerm_subnet.backend.id
    private_ip_address_allocation = "Static"
    private_ip_address            = var.monitoring_private_ip
    public_ip_address_id          = var.monitoring_public_ip ? azurerm_public_ip.monitoring[0].id : null
  }
}

resource "azurerm_linux_virtual_machine" "monitoring" {
  name                  = "jomsearch-monitoring"
  location              = local.location
  resource_group_name   = local.backend_rg_name
  size                  = var.monitoring_vm_size
  admin_username        = var.admin_username
  network_interface_ids = [azurerm_network_interface.monitoring.id]

  # A managed identity lets the VM authenticate to Azure without stored
  # secrets. It has no role assignments, so it grants nothing by itself, but
  # it is the baseline SonarCloud (terraform:S6378) checks for.
  identity {
    type = "SystemAssigned"
  }

  disable_password_authentication = true
  admin_ssh_key {
    username   = var.admin_username
    public_key = file(pathexpand(var.ssh_public_key_path))
  }

  os_disk {
    caching              = "ReadWrite"
    storage_account_type = var.os_disk_type
    disk_size_gb         = var.os_disk_size_gb
  }

  # Same OS as the app VM, ARM build to match the B2pts v2 size.
  source_image_reference {
    publisher = "Debian"
    offer     = "debian-13"
    sku       = "13-arm64"
    version   = "latest"
  }

  # cloud-init installs Docker, starts Prometheus + Grafana and sets up the
  # backup job on first boot. We use it instead of a remote-exec provisioner
  # because Terraform then needs no SSH connection (the VM has no public IP),
  # and it is logged on the VM in /var/log/cloud-init-output.log.
  # cloud-init only runs on first boot, and changing custom_data would
  # force a NEW VM, so later edits are ignored (see lifecycle below): fix a
  # running VM by hand, and the template is used for the next rebuild.
  # The service config is cloned from git instead of embedded here.
  custom_data = base64encode(templatefile("${path.module}/cloud-init/monitoring.yaml.tftpl", {
    repo_url               = var.repo_url
    repo_ref               = var.repo_ref
    admin_username         = var.admin_username
    grafana_admin_password = var.grafana_admin_password
    app_private_ip         = local.app_private_ip
    backup_password        = random_password.backup.result
  }))

  lifecycle {
    # A newer Debian image or an edited cloud-init must not replace a running VM.
    ignore_changes = [source_image_reference, custom_data]
  }
}

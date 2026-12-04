# Existing resources (read only, see variables.tf).
data "azurerm_resource_group" "main" {
  name = var.resource_group_name
}

data "azurerm_virtual_network" "main" {
  name                = var.vnet_name
  resource_group_name = data.azurerm_resource_group.main.name
}

data "azurerm_network_interface" "app" {
  name                = var.app_nic_name
  resource_group_name = data.azurerm_resource_group.main.name
}

locals {
  app_private_ip = data.azurerm_network_interface.app.private_ip_address
  location       = data.azurerm_resource_group.main.location
}

# Subnet for the monitoring VM. Its own NSG means its firewall rules live in
# code, not in the portal.
resource "azurerm_subnet" "backend" {
  name                 = "backendSubnet"
  resource_group_name  = data.azurerm_resource_group.main.name
  virtual_network_name = data.azurerm_virtual_network.main.name
  address_prefixes     = [var.backend_subnet_prefix]
  # The VM has no public IP by default, so it reaches the internet through
  # Azure's default outbound access. Stated explicitly because Azure is
  # phasing out that default for new subnets.
  default_outbound_access_enabled = true
}

resource "azurerm_network_security_group" "backend" {
  name                = "backendNSG"
  location            = local.location
  resource_group_name = data.azurerm_resource_group.main.name

  # SSH through the app VM as a jump host (ssh -J guts ...).
  security_rule {
    name                       = "allow-ssh-from-app"
    priority                   = 100
    direction                  = "Inbound"
    access                     = "Allow"
    protocol                   = "Tcp"
    source_port_range          = "*"
    destination_port_range     = "22"
    source_address_prefix      = "${local.app_private_ip}/32"
    destination_address_prefix = "*"
  }

  # Grafana, which nginx on the app VM serves at https://jomsearch.dk/grafana/.
  security_rule {
    name                       = "allow-grafana-from-app"
    priority                   = 110
    direction                  = "Inbound"
    access                     = "Allow"
    protocol                   = "Tcp"
    source_port_range          = "*"
    destination_port_range     = "3000"
    source_address_prefix      = "${local.app_private_ip}/32"
    destination_address_prefix = "${var.monitoring_private_ip}/32"
  }

  # Azure's built-in AllowVnetInBound rule (priority 65000) would otherwise let
  # every machine in the VNet reach every port. The internet is already blocked
  # by the built-in DenyAllInBound.
  security_rule {
    name                       = "deny-other-vnet-traffic"
    priority                   = 4000
    direction                  = "Inbound"
    access                     = "Deny"
    protocol                   = "*"
    source_port_range          = "*"
    destination_port_range     = "*"
    source_address_prefix      = "VirtualNetwork"
    destination_address_prefix = "*"
  }
}

# Direct SSH from the internet, only if the VM has a public IP.
resource "azurerm_network_security_rule" "ssh_public" {
  count                       = var.monitoring_public_ip ? 1 : 0
  name                        = "allow-ssh-public"
  priority                    = 120
  direction                   = "Inbound"
  access                      = "Allow"
  protocol                    = "Tcp"
  source_port_range           = "*"
  destination_port_range      = "22"
  source_address_prefixes     = var.admin_source_cidrs
  destination_address_prefix  = "*"
  resource_group_name         = data.azurerm_resource_group.main.name
  network_security_group_name = azurerm_network_security_group.backend.name
}

resource "azurerm_subnet_network_security_group_association" "backend" {
  subnet_id                 = azurerm_subnet.backend.id
  network_security_group_id = azurerm_network_security_group.backend.id
}

# The app VM ("guts") and its network. Created by hand with `az vm create`
# before we used Terraform, and adopted with the import blocks in imports.tf.
# Values match what exists in Azure, so the import changed nothing there.
# prevent_destroy: these run the live site, and the public IP is what the
# jomsearch.dk DNS record points at.

resource "azurerm_resource_group" "main" {
  name     = "guts"
  location = "swedencentral"

  lifecycle {
    prevent_destroy = true
  }
}

resource "azurerm_virtual_network" "main" {
  name                = "gutsVNET"
  location            = azurerm_resource_group.main.location
  resource_group_name = azurerm_resource_group.main.name
  address_space       = ["10.0.0.0/16"]
  # No inline subnet blocks: they would make Terraform remove every subnet
  # not listed there. Subnets are separate azurerm_subnet resources.
}

resource "azurerm_subnet" "app" {
  name                 = "gutsSubnet"
  resource_group_name  = azurerm_resource_group.main.name
  virtual_network_name = azurerm_virtual_network.main.name
  address_prefixes     = ["10.0.0.0/24"]
}

resource "azurerm_network_security_group" "app" {
  name                = "gutsNSG"
  location            = azurerm_resource_group.main.location
  resource_group_name = azurerm_resource_group.main.name

  security_rule {
    name                       = "default-allow-ssh"
    priority                   = 1000
    direction                  = "Inbound"
    access                     = "Allow"
    protocol                   = "Tcp"
    source_port_range          = "*"
    destination_port_range     = "22"
    source_address_prefix      = "*"
    destination_address_prefix = "*"
  }

  security_rule {
    name                       = "allow-http-https"
    priority                   = 1010
    direction                  = "Inbound"
    access                     = "Allow"
    protocol                   = "Tcp"
    source_port_range          = "*"
    destination_port_ranges    = ["80", "443"]
    source_address_prefix      = "*"
    destination_address_prefix = "*"
  }

  # HTTP/3 (QUIC) runs over UDP.
  security_rule {
    name                       = "allow-http3"
    priority                   = 1020
    direction                  = "Inbound"
    access                     = "Allow"
    protocol                   = "Udp"
    source_port_range          = "*"
    destination_port_range     = "443"
    source_address_prefix      = "*"
    destination_address_prefix = "*"
  }

  security_rule {
    name                       = "allow-8080"
    priority                   = 1030
    direction                  = "Inbound"
    access                     = "Allow"
    protocol                   = "Tcp"
    source_port_range          = "*"
    destination_port_range     = "8080"
    source_address_prefix      = "*"
    destination_address_prefix = "*"
  }
}

resource "azurerm_public_ip" "app" {
  name                = "gutsPublicIP"
  location            = azurerm_resource_group.main.location
  resource_group_name = azurerm_resource_group.main.name
  allocation_method   = "Static"
  sku                 = "Standard"

  lifecycle {
    prevent_destroy = true
  }
}

resource "azurerm_network_interface" "app" {
  name                = "gutsVMNic"
  location            = azurerm_resource_group.main.location
  resource_group_name = azurerm_resource_group.main.name

  ip_configuration {
    name                          = "ipconfigguts"
    subnet_id                     = azurerm_subnet.app.id
    private_ip_address_allocation = "Dynamic"
    public_ip_address_id          = azurerm_public_ip.app.id
  }
}

resource "azurerm_network_interface_security_group_association" "app" {
  network_interface_id      = azurerm_network_interface.app.id
  network_security_group_id = azurerm_network_security_group.app.id
}

resource "azurerm_linux_virtual_machine" "app" {
  name                  = "guts"
  location              = azurerm_resource_group.main.location
  resource_group_name   = azurerm_resource_group.main.name
  size                  = "Standard_B2ats_v2"
  admin_username        = "adminuser"
  network_interface_ids = [azurerm_network_interface.app.id]

  # A managed identity lets the VM authenticate to Azure without stored
  # secrets. It has no role assignments, so it grants nothing by itself, but
  # it is the baseline SonarCloud (terraform:S6378) checks for.
  identity {
    type = "SystemAssigned"
  }

  disable_password_authentication = true
  # The RSA key az vm create generated. Our own keys were added to
  # ~/.ssh/authorized_keys on the VM later. Changing this would REPLACE the VM.
  admin_ssh_key {
    username   = "adminuser"
    public_key = "ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABAQCuxLIGTSONtHAld7PoHN03mfvthv0yMMcOqixTNKddWHkX2lG4u0kmvrudbulcQEjHamciItlCZqglzX/NJdj6myaMOhNivaJYGzD1cUKxaT7t9ArNJaWduXhCwbqnCh8Xxl3tA+3A3YKyS8VKacCRn/Ji83Q9Sp3R8H7pGZ5aSmclJ0vn+yGXYE+16AIV0wpgoFnpl3CqYnVdIEMTpXiJNiwiCU5h4KtKBOF95KpVDjHgXu7DlTXOhVNNWbWyMUc5/UBUve7kWMOkKLfjC3XwOHE6+Tu0ov8Xsu10qTb23y78t7I0Q3DGtlVXpOu84ngbVlIYKP0g8YxrTVM050Kv"
  }

  os_disk {
    name                 = "guts_OsDisk_1_0f632e0646f749eea286cb55c92a2086"
    caching              = "ReadWrite"
    storage_account_type = "Premium_LRS" # free P6
    disk_size_gb         = 64
  }

  source_image_reference {
    publisher = "Debian"
    offer     = "debian-13"
    sku       = "13-gen2"
    version   = "latest"
  }

  lifecycle {
    prevent_destroy = true
    ignore_changes  = [source_image_reference]
  }
}

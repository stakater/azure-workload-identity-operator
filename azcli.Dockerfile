# Use specific Azure CLI version 2.78.0
FROM mcr.microsoft.com/azure-cli:2.78.0

# Install only tar (curl is already available in base image)
RUN tdnf install -y tar && \
    tdnf clean all

# Download and install azwi CLI
RUN curl -L https://github.com/Azure/azure-workload-identity/releases/download/v1.5.1/azwi-v1.5.1-linux-amd64.tar.gz -o /tmp/azwi.tar.gz && \
    tar -xzf /tmp/azwi.tar.gz -C /tmp/ && \
    mv /tmp/azwi /usr/local/bin/azwi && \
    chmod +x /usr/local/bin/azwi && \
    rm /tmp/azwi.tar.gz

# Verify installations
RUN az --version && azwi version

# Set working directory
WORKDIR /workspace

# Default command
CMD ["/bin/bash"]

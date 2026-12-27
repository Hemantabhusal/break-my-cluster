variable "kubeconfig_path" {
  description = "Path to the kubeconfig file for the k3d cluster."
  type        = string
  default     = "~/.kube/config"
}

variable "kube_context" {
  description = "Kubernetes context name. Must match this project's cluster."
  type        = string
  default     = "k3d-break-my-cluster"
}

variable "config_repo_url" {
  description = "Git URL of the config repository watched by Argo CD."
  type        = string
  default     = "https://github.com/Hemantabhusal/break-my-cluster-deploy.git"
}

variable "config_repo_revision" {
  description = "Git branch or revision watched by Argo CD."
  type        = string
  default     = "main"
}

variable "install_root_app" {
  description = "Create the root Argo CD Application pointing to the config repository."
  type        = bool
  default     = false
}

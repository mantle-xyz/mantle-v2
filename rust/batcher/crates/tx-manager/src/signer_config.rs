//! Signer configuration for wallet construction.
//!
//! [MANTLE] Base's `SignerConfig` chose between a local key and a remote op-signer sidecar. The
//! batcher instead wraps the signer vendored from op-succinct (`batcher-kms-signer`), so it is
//! configured by the same environment variables as the op-succinct proposer.

use std::fmt;

use alloy_network::EthereumWallet;
use alloy_primitives::Address;
use alloy_signer_local::PrivateKeySigner;
use batcher_kms_signer::Signer;

use crate::TxManagerError;

/// Describes how to construct an [`EthereumWallet`].
///
/// Used by [`SimpleTxManager::new`](crate::SimpleTxManager::new) to build the
/// wallet internally.
///
/// Cloning this config clones local private-key material for a local signer.
/// Keep clones limited to startup wiring; use [`Self::address`] when only the
/// sender address is needed.
#[derive(Clone)]
pub struct SignerConfig(Signer);

impl fmt::Debug for SignerConfig {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        let kind = match &self.0 {
            Signer::LocalSigner(_) => "Local",
            Signer::CloudHsmSigner(_) => "GcpKms",
            Signer::AwsKmsSigner(_) => "AwsKms",
            Signer::Web3Signer(..) => "Web3Signer",
        };
        f.debug_struct(kind).field("address", &self.0.address()).finish()
    }
}

impl SignerConfig {
    /// Creates a local signer config from a [`PrivateKeySigner`].
    pub const fn local(signer: PrivateKeySigner) -> Self {
        Self(Signer::LocalSigner(signer))
    }

    /// Builds the signer selected by the environment, with op-succinct's rules
    /// ([`Signer::from_env`]): exactly one of GCP KMS (`HSM_API_NAME` + `HSM_CREDENTIALS`, or the
    /// `GOOGLE_*` keyring variables), AWS KMS (`L1_SIGNER_AWS_KMS_KEY_ID`) or `PRIVATE_KEY`. A
    /// KMS signer signs a probe digest before this returns, so a mis-wired key fails at startup.
    ///
    /// # Errors
    ///
    /// Returns [`TxManagerError::InvalidConfig`] if the environment selects no signer, more than
    /// one, or a `Web3Signer` endpoint, or if the signer cannot be built or probed.
    pub async fn from_env() -> Result<Self, TxManagerError> {
        let signer = Signer::from_env()
            .await
            .map_err(|e| TxManagerError::InvalidConfig(format!("signer: {e:#}")))?;
        Self::try_from(signer)
    }

    /// Returns the sender address for this signer configuration.
    pub fn address(&self) -> Address {
        self.0.address()
    }

    /// Builds an [`EthereumWallet`] from this configuration.
    ///
    /// # Errors
    ///
    /// Infallible for the signers [`SignerConfig`] admits; the `Result` is kept from Base's API.
    pub fn build_wallet(self) -> Result<EthereumWallet, TxManagerError> {
        match self.0 {
            Signer::LocalSigner(signer) => Ok(EthereumWallet::new(signer)),
            Signer::CloudHsmSigner(signer) => Ok(EthereumWallet::new(signer)),
            Signer::AwsKmsSigner(signer) => Ok(EthereumWallet::new(signer)),
            Signer::Web3Signer(..) => Err(Self::web3_signer_refused()),
        }
    }

    fn web3_signer_refused() -> TxManagerError {
        TxManagerError::InvalidConfig(
            "signer: Web3Signer signs over JSON-RPC and is not supported by the batcher".into(),
        )
    }
}

impl TryFrom<Signer> for SignerConfig {
    type Error = TxManagerError;

    /// Admits every signer that signs locally or through a KMS. A `Web3Signer` endpoint signs
    /// over JSON-RPC instead, which the transaction manager does not support, so it is refused
    /// here, before startup goes any further.
    fn try_from(signer: Signer) -> Result<Self, Self::Error> {
        match signer {
            Signer::Web3Signer(..) => Err(Self::web3_signer_refused()),
            signer => Ok(Self(signer)),
        }
    }
}

#[cfg(test)]
mod tests {
    use alloy_primitives::address;

    use super::*;

    #[test]
    fn local_valid_key_produces_wallet() {
        let signer = PrivateKeySigner::from_slice(&[0x01; 32]).expect("valid key");
        let expected = signer.address();
        let config = SignerConfig::local(signer);
        assert_eq!(config.address(), expected);
        let wallet = config.build_wallet().expect("local wallet");
        assert_eq!(wallet.default_signer().address(), expected);
    }

    #[test]
    fn web3_signer_is_refused() {
        let signer = Signer::Web3Signer(
            "http://127.0.0.1:9000".parse().unwrap(),
            address!("0x4242424242424242424242424242424242424242"),
        );
        assert!(matches!(
            SignerConfig::try_from(signer),
            Err(TxManagerError::InvalidConfig(message)) if message.contains("Web3Signer")
        ));
    }

    /// Debug names the signer kind and its address. (Key material never reaches Debug: alloy's
    /// `LocalSigner` prints only its address and chain id.)
    #[test]
    fn debug_shows_the_signer_kind_and_address() {
        let signer = PrivateKeySigner::from_slice(&[0x01; 32]).expect("valid key");
        let debug = format!("{:?}", SignerConfig::local(signer.clone()));
        assert_eq!(debug, format!("Local {{ address: {:?} }}", signer.address()));
    }
}

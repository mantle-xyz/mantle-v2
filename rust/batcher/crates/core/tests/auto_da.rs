//! [MANTLE] The driver hands the DA type preference of a DA type `auto` batcher to the pipeline.

use std::{sync::Arc, time::Duration};

use batcher_core::test_utils::{BlockStub, DriverFixture, ScriptedTxManager, TrackingPipeline};
use batcher_encoder::DaType;
use batcher_runtime::{
    Cancellation, Clock, Spawner,
    deterministic::{Config, Runner},
};
use batcher_source::{L2BlockEvent, test_utils::ChannelBlockSource};

/// A preference sent while the driver runs reaches the pipeline on the next CPU phase, and so
/// does its withdrawal.
#[test]
fn the_latest_preference_reaches_the_pipeline() {
    Runner::start(Config::seeded(0), |ctx| async move {
        let (source, source_tx) = ChannelBlockSource::new();
        let pipeline = TrackingPipeline::new();
        let preference = Arc::clone(&pipeline.da_preference);

        let (driver, handles) =
            DriverFixture::new(ctx.clone(), pipeline, ScriptedTxManager::confirming_at(1))
                .source(source)
                .build();
        let handle = ctx.spawn(driver.run());

        ctx.sleep(Duration::from_millis(30)).await;
        assert_eq!(*preference.lock().unwrap(), None, "no preference unless one is sent");

        // A preference does not wake the driver by itself: it is read on the next CPU phase,
        // which a delivered block starts.
        handles.da_preference_tx.send(Some(DaType::Calldata)).unwrap();
        source_tx.send(L2BlockEvent::Block(Box::new(BlockStub::with_number(1)))).unwrap();
        ctx.sleep(Duration::from_millis(30)).await;
        assert_eq!(*preference.lock().unwrap(), Some(DaType::Calldata));

        handles.da_preference_tx.send(None).unwrap();
        source_tx.send(L2BlockEvent::Block(Box::new(BlockStub::with_number(2)))).unwrap();
        ctx.sleep(Duration::from_millis(30)).await;
        assert_eq!(*preference.lock().unwrap(), None);

        ctx.cancel();
        assert!(handle.await.unwrap().is_ok());
    });
}
